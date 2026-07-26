/*
Copyright 2025 Kubotal

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package connections

import (
	"context"
	"fmt"
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/kubopackage"
	"kubocd/internal/kuboschema"
	"kubocd/internal/misc"
	"sort"

	k8serror "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Key identifies a Connection (namespaced) or a ClusterConnection (empty
// Namespace) a release may consume.
type Key struct {
	Namespace string
	Name      string
}

// Scope carries the TWO namespaces of a release, which are distinct as soon as
// spec.targetNamespace differs from the namespace of the Release object:
//   - ReleaseNamespace holds the Release object, and the resources its author
//     declares next to it. This is where a namespaced Connection is looked up.
//   - ConsumerNamespace is where Helm deploys the workloads, so where the Pods
//     run. This is the only namespace where copying a Secret serves a purpose,
//     as a Pod mounts the Secrets of its OWN namespace only.
//
// Confusing the two hands the consumer a Secret name it cannot mount.
type Scope struct {
	ReleaseNamespace  string
	ConsumerNamespace string
}

// ScopeOf derives the scope of a release. spec.targetNamespace is optional:
// GroomRelease defaults it to the namespace of the object, but it is a plain
// optional field of the CRD, and the deletion path runs before any grooming.
// An empty value therefore falls back to the namespace of the Release object,
// which is where the modules deploy in that case.
func ScopeOf(release *kv1alpha1.Release) Scope {
	scope := Scope{
		ReleaseNamespace:  release.Namespace,
		ConsumerNamespace: release.Spec.TargetNamespace,
	}
	if scope.ConsumerNamespace == "" {
		scope.ConsumerNamespace = release.Namespace
	}
	return scope
}

func (k Key) String() string {
	if k.Namespace == "" {
		return "cluster:" + k.Name
	}
	return k.Namespace + ":" + k.Name
}

// ReleaseResolution is the result of the connection resolution pre-pass of a
// release, run BEFORE any module rendering.
type ReleaseResolution struct {
	// Parameters is a copy of the release parameters where each connectionRef
	// has been substituted by the resolved connection object.
	Parameters map[string]interface{}
	// Context is a copy of the release context where each variable declared as
	// connectionRef in schema.context has been substituted by the resolved
	// connection object. Non-declared variables are left untouched.
	Context map[string]interface{}
	// Waiting lists the targets which are missing or not ready yet. Non-empty
	// Waiting means the release must be gated (WAIT_CONNECTIONS).
	Waiting []string
	// WatchKeys lists every Connection/ClusterConnection of interest for this
	// release (resolved or awaited), for consumer re-reconciliation.
	WatchKeys []Key
	// SecretCopies lists the Secrets to replicate in the CONSUMER namespace to
	// make the resolved connections actually mountable.
	SecretCopies []SecretCopy
}

// target is a fetched Connection or ClusterConnection, normalized.
type target struct {
	key        Key
	spec       kv1alpha1.ConnectionSpec
	conditions []metav1.Condition
}

// refValue is a parsed connectionRef value from parameters or context.
type refValue struct {
	name           string
	namespace      string // explicit namespace, if any
	secretOverride string
}

func parseRefValue(value interface{}) (*refValue, error) {
	switch v := value.(type) {
	case string:
		if v == "" {
			return nil, fmt.Errorf("empty connection name")
		}
		return &refValue{name: v}, nil
	case map[string]interface{}:
		ref, ok := v["ref"].(map[string]interface{})
		if !ok {
			return nil, fmt.Errorf("missing 'ref' object")
		}
		name, _ := ref["name"].(string)
		if name == "" {
			return nil, fmt.Errorf("missing 'ref.name'")
		}
		namespace, _ := ref["namespace"].(string)
		result := &refValue{name: name, namespace: namespace}
		if secretRef, ok := v["secretRef"].(map[string]interface{}); ok {
			result.secretOverride, _ = secretRef["name"].(string)
		}
		return result, nil
	default:
		return nil, fmt.Errorf("must be a connection name (string) or a {ref: {name, namespace}} object (was %T)", value)
	}
}

// ResolveForRelease resolves all the connection references of a release:
// - parameters declared with type connectionRef in schema.parameters
// - context variables declared with type connectionRef in schema.context
// It returns fatal errors (bad reference, unknown contract, values not
// conforming) as error. Missing or not-ready targets are NOT errors: they are
// reported in Waiting, and the release is expected to be gated.
func ResolveForRelease(ctx context.Context, c client.Client, scope Scope, pckContainer *kubopackage.PckContainer, kcontext map[string]interface{}, parameters map[string]interface{}) (*ReleaseResolution, error) {
	if len(pckContainer.ParameterConnectionRefs) == 0 && len(pckContainer.ContextConnectionRefs) == 0 {
		// Fast path: nothing to resolve, nothing will be substituted, no need
		// to deep-copy the whole parameters/context trees.
		return &ReleaseResolution{
			Parameters:   parameters,
			Context:      kcontext,
			Waiting:      make([]string, 0),
			WatchKeys:    make([]Key, 0),
			SecretCopies: make([]SecretCopy, 0),
		}, nil
	}
	resolution := &ReleaseResolution{
		Parameters:   misc.DeepCopyMap(parameters),
		Context:      misc.DeepCopyMap(kcontext),
		Waiting:      make([]string, 0),
		WatchKeys:    make([]Key, 0),
		SecretCopies: make([]SecretCopy, 0),
	}
	err := resolveRefs(ctx, c, scope, pckContainer.ParameterConnectionRefs, resolution.Parameters, "parameter", resolution)
	if err != nil {
		return nil, err
	}
	err = resolveRefs(ctx, c, scope, pckContainer.ContextConnectionRefs, resolution.Context, "context variable", resolution)
	if err != nil {
		return nil, err
	}
	return resolution, nil
}

func resolveRefs(ctx context.Context, c client.Client, scope Scope, refs map[string]kuboschema.ConnectionRefInfo, data map[string]interface{}, what string, resolution *ReleaseResolution) error {
	// Sort paths for deterministic processing and reporting
	paths := make([]string, 0, len(refs))
	for path := range refs {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		info := refs[path]
		value, found := misc.GetPath(data, path)
		if !found || value == nil || value == "" {
			if info.Required {
				return fmt.Errorf("%s '%s': a connection reference (contract '%s') is required but not set", what, path, info.Contract)
			}
			continue
		}
		ref, err := parseRefValue(value)
		if err != nil {
			return fmt.Errorf("%s '%s': invalid connection reference: %w", what, path, err)
		}
		object, waitKeys, err := resolveRef(ctx, c, scope, ref, info.Contract, resolution)
		if err != nil {
			return fmt.Errorf("%s '%s': %w", what, path, err)
		}
		resolution.WatchKeys = append(resolution.WatchKeys, waitKeys...)
		if object == nil {
			// Missing or not ready. Report the first candidate as the awaited one.
			resolution.Waiting = append(resolution.Waiting, waitKeys[0].String())
			continue
		}
		if !misc.SetPath(data, path, object) {
			return fmt.Errorf("%s '%s': unable to substitute resolved connection", what, path)
		}
	}
	return nil
}

// resolveRef resolves a single parsed reference.
// Returns (nil, candidates, nil) when the target is missing or not ready:
// the caller must gate the release and watch the candidate keys.
func resolveRef(ctx context.Context, c client.Client, scope Scope, ref *refValue, wantContract string, resolution *ReleaseResolution) (map[string]interface{}, []Key, error) {
	tgt, candidates, err := fetchTarget(ctx, c, scope.ReleaseNamespace, ref)
	if err != nil {
		return nil, nil, err
	}
	if tgt == nil {
		return nil, candidates, nil
	}
	if wantContract != "" && tgt.spec.Contract != wantContract {
		return nil, nil, fmt.Errorf("connection '%s' implements contract '%s' while '%s' is expected", tgt.key.String(), tgt.spec.Contract, wantContract)
	}
	if !kv1alpha1.ConnectionReady(tgt.conditions) {
		return nil, candidates, nil
	}
	contract := &kv1alpha1.Contract{}
	err = c.Get(ctx, types.NamespacedName{Name: tgt.spec.Contract}, contract)
	if err != nil {
		if k8serror.IsNotFound(err) {
			return nil, nil, fmt.Errorf("contract '%s' referenced by connection '%s' not found", tgt.spec.Contract, tgt.key.String())
		}
		return nil, nil, err
	}
	err = ValidateAgainstContract(contract, tgt.spec.Values)
	if err != nil {
		return nil, nil, fmt.Errorf("connection '%s': %w", tgt.key.String(), err)
	}
	values, err := JsonToMap(tgt.spec.Values)
	if err != nil {
		return nil, nil, fmt.Errorf("connection '%s': invalid values: %w", tgt.key.String(), err)
	}
	// Source secret and ITS namespace:
	// - a consumer override lives in the CONSUMER namespace, where the pods run
	// - a namespaced Connection secret lives in the Connection namespace
	// - a ClusterConnection secret lives where its secretRef.namespace says
	secretName := ""
	secretNamespace := ""
	if ref.secretOverride != "" {
		secretName = ref.secretOverride
		secretNamespace = scope.ConsumerNamespace
	} else if tgt.spec.SecretRef != nil {
		secretName = tgt.spec.SecretRef.Name
		if tgt.key.Namespace != "" {
			secretNamespace = tgt.key.Namespace
		} else {
			// The webhook enforces this, but it ships in a separate chart: a
			// controller-only install must not silently render an empty namespace.
			if tgt.spec.SecretRef.Namespace == "" {
				return nil, nil, fmt.Errorf("clusterconnection '%s': secretRef.namespace is required (no namespace to resolve the Secret in)", tgt.key.Name)
			}
			secretNamespace = tgt.spec.SecretRef.Namespace
		}
		if secretNamespace != scope.ConsumerNamespace {
			// A Pod only mounts Secrets of its own namespace: what the consumer
			// gets is the LOCAL COPY the controller replicates for it, never the
			// cross-namespace source, which would resolve and then fail at mount.
			// 'local' is the namespace the WORKLOADS run in, which is the target
			// namespace of the release, not the one holding the Release object.
			localCopy := SecretCopy{
				Connection:      tgt.key,
				SourceName:      secretName,
				SourceNamespace: secretNamespace,
				LocalName:       SecretCopyName(tgt.key),
				LocalNamespace:  scope.ConsumerNamespace,
			}
			resolution.addSecretCopy(localCopy)
			secretName = localCopy.LocalName
			secretNamespace = scope.ConsumerNamespace
		}
	}
	object := map[string]interface{}{
		"name":      tgt.key.Name,
		"namespace": tgt.key.Namespace,
		"contract":  tgt.spec.Contract,
		"values":    values,
		// Always present, so templates can use .secret.name unconditionally
		"secret": map[string]interface{}{
			"name":      secretName,
			"namespace": secretNamespace,
		},
	}
	// Watch every CANDIDATE, not only the resolved key: after a fallback to a
	// ClusterConnection, the creation of a shadowing namespaced Connection must
	// re-trigger the consumer.
	return object, candidates, nil
}

// fetchTarget fetches the referenced Connection. Without an explicit
// namespace, the lookup order is: Connection in the namespace of the RELEASE
// OBJECT (where its author declares things, whatever the target namespace of
// the deployment), then ClusterConnection.
// Returns (nil, candidates, nil) if none is found.
func fetchTarget(ctx context.Context, c client.Client, releaseNamespace string, ref *refValue) (*target, []Key, error) {
	namespace := ref.namespace
	fallbackToCluster := false
	if namespace == "" {
		namespace = releaseNamespace
		fallbackToCluster = true
	}
	candidates := []Key{{Namespace: namespace, Name: ref.name}}
	connection := &kv1alpha1.Connection{}
	err := c.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.name}, connection)
	if err == nil {
		return &target{
			key:        Key{Namespace: namespace, Name: ref.name},
			spec:       connection.Spec,
			conditions: connection.Status.Conditions,
		}, candidates, nil
	}
	if !k8serror.IsNotFound(err) {
		return nil, nil, err
	}
	if !fallbackToCluster {
		return nil, candidates, nil
	}
	clusterKey := Key{Name: ref.name}
	candidates = append(candidates, clusterKey)
	clusterConnection := &kv1alpha1.ClusterConnection{}
	err = c.Get(ctx, types.NamespacedName{Name: ref.name}, clusterConnection)
	if err == nil {
		return &target{
			key:        clusterKey,
			spec:       clusterConnection.Spec,
			conditions: clusterConnection.Status.Conditions,
		}, candidates, nil
	}
	if !k8serror.IsNotFound(err) {
		return nil, nil, err
	}
	return nil, candidates, nil
}
