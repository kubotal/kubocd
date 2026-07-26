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

package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/connections"
	"maps"
	"reflect"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// ConnectionSecretLabel marks the local copies of connection Secrets, so they
// can be listed back for pruning.
const ConnectionSecretLabel = "kubocd.kubotal.io/connection-secret"

// ConnectionSecretLabelValue is the (constant) value of ConnectionSecretLabel:
// the connection name would not fit, label values are capped at 63 characters
// while a connection name may reach 253.
const ConnectionSecretLabelValue = "true"

// ConnectionSecretSourceAnnotation records the provenance of a copy, for anybody
// wondering which Secret to edit to change these credentials.
const ConnectionSecretSourceAnnotation = "kubocd.kubotal.io/connection-secret-source"

// ConnectionSecretHashAnnotation carries the digest of the copied content. It is
// what makes a credential ROTATION readable: same object, same keys, different
// values.
const ConnectionSecretHashAnnotation = "kubocd.kubotal.io/connection-secret-hash"

// ConnectionSecretConsumersAnnotation lists the releases a copy is kept alive
// for, as a sorted '<namespace>/<name>' comma-separated list. An ownerReference
// does NOT cross namespaces, so a copy landing in the target namespace of a
// release declared elsewhere cannot carry one: this annotation is what tells
// the last departing consumer that it may delete the object. It is maintained
// on every copy, cross-namespace or not, so a single rule decides the deletion.
const ConnectionSecretConsumersAnnotation = "kubocd.kubotal.io/connection-secret-consumers"

// connectionSecretConsumerIndex indexes the copies by the releases they are
// kept alive for. It answers 'which copies claim this release, WHEREVER they
// landed', which the namespace of the current spec cannot: a release which
// changed its targetNamespace left one behind, holding credentials in a
// namespace nobody relates to it anymore. Walking every Secret of the cluster
// would answer it too, on a hot path, for every release, at every pass.
const connectionSecretConsumerIndex = "connectionSecretConsumerIndex"

// errConnectionSecretNamespaceAbsent reports the one create failure which is
// not the fault of the release: the target namespace does not exist YET. See
// handleConnectionSecrets for why this cannot be an error.
var errConnectionSecretNamespaceAbsent = errors.New("target namespace not created yet")

// IndexConnectionSecretConsumers registers connectionSecretConsumerIndex on the
// cache of a manager. Must be called on every manager running the release
// reconciler, as the pruning of the copies reads that index.
func IndexConnectionSecretConsumers(ctx context.Context, indexer client.FieldIndexer) error {
	return indexer.IndexField(ctx, &corev1.Secret{}, connectionSecretConsumerIndex, func(rawObj client.Object) []string {
		secret, ok := rawObj.(*corev1.Secret)
		if !ok || secret.Labels[ConnectionSecretLabel] != ConnectionSecretLabelValue {
			return nil
		}
		return connectionSecretConsumers(secret.Annotations)
	})
}

// handleConnectionSecrets replicates in the CONSUMER namespace of the release
// (spec.targetNamespace, where its pods run) the Secrets of the connections it
// consumes, and drops the copies it no longer needs.
// Called only once every connection is resolved: while some are still awaited
// the desired set is incomplete, and pruning on it would pull a Secret from
// under the pods of a release merely waiting for a producer upgrade.
//
// A target namespace which does not exist yet is NOT an error: with
// spec.createNamespace, that namespace is created by the very HelmRelease this
// reconcile has not reached yet. Refusing to go further would be a deadlock,
// waiting for something only the rest of this function's caller can produce.
// The copy is postponed, and the release requeued (see pendingSecretCopies).
func (r *ReleaseReconciler) handleConnectionSecrets(op *releaseOperation, resolution *connections.ReleaseResolution) ReconcileError {
	keep := make(map[types.NamespacedName]bool, len(resolution.SecretCopies))
	for idx := range resolution.SecretCopies {
		wanted := &resolution.SecretCopies[idx]
		keep[types.NamespacedName{Namespace: wanted.LocalNamespace, Name: wanted.LocalName}] = true
		reconcileError := r.applyConnectionSecret(op, wanted)
		if reconcileError == nil {
			continue
		}
		if errors.Is(reconcileError.GetBaseError(), errConnectionSecretNamespaceAbsent) {
			// V(1): this repeats at every requeue until the namespace shows up,
			// so it is a waiting state, not a transition.
			op.logger.V(1).Info("Postponing connection secret copy: target namespace not created yet",
				"secret", wanted.LocalName, "namespace", wanted.LocalNamespace, "connection", wanted.Connection.String())
			op.pendingSecretCopies = append(op.pendingSecretCopies, wanted.LocalNamespace+"/"+wanted.LocalName)
			continue
		}
		return reconcileError
	}
	// The index yields the copies claiming this release wherever they are, so a
	// former target namespace is cleaned up too. The namespace scan is there for
	// the copies of a release whose annotation predates this index.
	scope := connections.ScopeOf(op.release)
	return r.dropConnectionSecrets(op, keep, []string{scope.ConsumerNamespace, scope.ReleaseNamespace})
}

// applyConnectionSecret creates or refreshes ONE copy, in the consumer
// namespace. It is registered as a consumer of it, and additionally owns it
// through an ownerReference when that namespace is its own: an ownerReference
// cannot cross namespaces, but where it can be set it survives a controller
// which would be down at deletion time.
func (r *ReleaseReconciler) applyConnectionSecret(op *releaseOperation, wanted *connections.SecretCopy) ReconcileError {
	source := &corev1.Secret{}
	err := r.Get(op.ctx, types.NamespacedName{Namespace: wanted.SourceNamespace, Name: wanted.SourceName}, source)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return NewReconcileError(fmt.Errorf("secret '%s/%s' of connection '%s' not found", wanted.SourceNamespace, wanted.SourceName, wanted.Connection.String()), false, "ConnectionSecret")
		}
		return NewReconcileError(fmt.Errorf("unable to fetch secret '%s/%s': %w", wanted.SourceNamespace, wanted.SourceName, err), false, "ConnectionSecret")
	}
	hash := hashSecretData(source.Data)
	current := &corev1.Secret{}
	err = r.Get(op.ctx, types.NamespacedName{Namespace: wanted.LocalNamespace, Name: wanted.LocalName}, current)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return NewReconcileError(fmt.Errorf("on secret '%s/%s': %w", wanted.LocalNamespace, wanted.LocalName, err), false, "ConnectionSecret")
		}
		desired := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      wanted.LocalName,
				Namespace: wanted.LocalNamespace,
			},
			Type: source.Type,
		}
		setConnectionSecretContent(desired, source, wanted, hash)
		reconcileError := r.claimConnectionSecret(op, desired, wanted)
		if reconcileError != nil {
			return reconcileError
		}
		op.logger.V(0).Info("Creating connection secret copy", "secret", wanted.LocalName, "namespace", wanted.LocalNamespace, "connection", wanted.Connection.String())
		err = r.Create(op.ctx, desired)
		if err != nil {
			if apierrors.IsNotFound(err) {
				// The source Secret was read above, and the copy itself is what we
				// are creating: the only object a create can report missing here is
				// the namespace hosting it.
				return NewReconcileError(fmt.Errorf("unable to create secret '%s/%s': %w", wanted.LocalNamespace, wanted.LocalName, errConnectionSecretNamespaceAbsent), false, "ConnectionSecret")
			}
			return NewReconcileError(fmt.Errorf("unable to create secret '%s/%s': %w", wanted.LocalNamespace, wanted.LocalName, err), false, "ConnectionSecret")
		}
		r.Event(op.release, "Normal", "ConnectionSecretCreated", fmt.Sprintf("Copied Secret %q from namespace %q into namespace %q", wanted.SourceName, wanted.SourceNamespace, wanted.LocalNamespace))
		return nil
	}
	if current.Labels[ConnectionSecretLabel] != ConnectionSecretLabelValue {
		// The name is derived, so this is a genuine collision with a Secret we do
		// not manage: overwriting it would destroy somebody else's data.
		return NewReconcileError(fmt.Errorf("secret '%s' already exists in namespace '%s' and is not a connection secret copy", wanted.LocalName, wanted.LocalNamespace), false, "ConnectionSecret")
	}
	updated := current.DeepCopy()
	setConnectionSecretContent(updated, source, wanted, hash)
	reconcileError := r.claimConnectionSecret(op, updated, wanted)
	if reconcileError != nil {
		return reconcileError
	}
	if maps.EqualFunc(current.Data, updated.Data, bytes.Equal) &&
		reflect.DeepEqual(current.Annotations, updated.Annotations) &&
		reflect.DeepEqual(current.Labels, updated.Labels) &&
		len(current.OwnerReferences) == len(updated.OwnerReferences) {
		// Nothing moved: a blind update would bump the resourceVersion of every
		// copy on every reconcile, and wake up every consumer through the watch.
		// The comparison is on the CONTENT, not on the digest annotation: an
		// edited copy must be put back in line, whatever its annotations claim.
		return nil
	}
	op.logger.V(0).Info("Updating connection secret copy", "secret", wanted.LocalName, "namespace", wanted.LocalNamespace, "connection", wanted.Connection.String())
	err = r.Update(op.ctx, updated)
	if err != nil {
		return NewReconcileError(fmt.Errorf("unable to update secret '%s/%s': %w", wanted.LocalNamespace, wanted.LocalName, err), false, "ConnectionSecret")
	}
	return nil
}

// claimConnectionSecret registers the release as a consumer of a copy: always
// in the consumers annotation, and in the ownerReferences when the copy shares
// its namespace (the garbage collector refuses, and Kubernetes may collect as
// an orphan, an ownerReference pointing at another namespace).
func (r *ReleaseReconciler) claimConnectionSecret(op *releaseOperation, secret *corev1.Secret, wanted *connections.SecretCopy) ReconcileError {
	addConnectionSecretConsumer(secret, op.release)
	if wanted.LocalNamespace != op.release.Namespace {
		return nil
	}
	err := controllerutil.SetOwnerReference(op.release, secret, r.Scheme())
	if err != nil {
		return NewReconcileError(fmt.Errorf("unable to set owner reference on secret '%s': %w", wanted.LocalName, err), false, "ConnectionSecret")
	}
	return nil
}

// setConnectionSecretContent aligns a copy with its source: content, provenance
// and digest. Foreign labels and annotations are preserved, as on the exposed
// Connections: the object is ours, but users do add their own markers on it.
func setConnectionSecretContent(secret *corev1.Secret, source *corev1.Secret, wanted *connections.SecretCopy, hash string) {
	data := make(map[string][]byte, len(source.Data))
	for key, value := range source.Data {
		data[key] = append([]byte(nil), value...)
	}
	secret.Data = data
	if secret.Labels == nil {
		secret.Labels = map[string]string{}
	}
	secret.Labels[ConnectionSecretLabel] = ConnectionSecretLabelValue
	if secret.Annotations == nil {
		secret.Annotations = map[string]string{}
	}
	secret.Annotations[ConnectionSecretSourceAnnotation] = fmt.Sprintf("%s/%s", wanted.SourceNamespace, wanted.SourceName)
	secret.Annotations[ConnectionSecretHashAnnotation] = hash
}

// dropConnectionSecrets withdraws this release from the copies which are not in
// 'keep'. The candidates come from several listings which do overlap, so they
// are gathered by identity first: releasing the same copy twice in one pass
// would send the second update with a resourceVersion the first one has just
// obsoleted.
func (r *ReleaseReconciler) dropConnectionSecrets(op *releaseOperation, keep map[types.NamespacedName]bool, namespaces []string) ReconcileError {
	candidates := make(map[types.NamespacedName]*corev1.Secret)
	for _, listOptions := range connectionSecretListOptions(op.release, namespaces) {
		existing := &corev1.SecretList{}
		err := r.List(op.ctx, existing, listOptions...)
		if err != nil {
			return NewReconcileError(fmt.Errorf("unable to list connection secret copies: %w", err), false, "ConnectionSecret")
		}
		for idx := range existing.Items {
			item := &existing.Items[idx]
			key := types.NamespacedName{Namespace: item.Namespace, Name: item.Name}
			if keep[key] {
				continue
			}
			candidates[key] = item
		}
	}
	for _, key := range sortedNamespacedNames(candidates) {
		reconcileError := r.releaseConnectionSecret(op, candidates[key])
		if reconcileError != nil {
			return reconcileError
		}
	}
	return nil
}

// connectionSecretListOptions builds the listings locating the copies of a
// release: the indexed one, which finds them wherever they landed, and one per
// given namespace (duplicates removed) for the copies whose bookkeeping
// predates the index.
func connectionSecretListOptions(release *kv1alpha1.Release, namespaces []string) [][]client.ListOption {
	selector := client.MatchingLabels{ConnectionSecretLabel: ConnectionSecretLabelValue}
	options := [][]client.ListOption{
		{client.MatchingFields{connectionSecretConsumerIndex: connectionSecretConsumerID(release)}},
	}
	seen := make(map[string]bool, len(namespaces))
	for _, namespace := range namespaces {
		if namespace == "" || seen[namespace] {
			continue
		}
		seen[namespace] = true
		options = append(options, []client.ListOption{client.InNamespace(namespace), selector})
	}
	return options
}

// sortedNamespacedNames orders the keys of a map, so a pass processes the
// copies (and logs them) in a stable order.
func sortedNamespacedNames(items map[types.NamespacedName]*corev1.Secret) []types.NamespacedName {
	keys := make([]types.NamespacedName, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Namespace != keys[j].Namespace {
			return keys[i].Namespace < keys[j].Namespace
		}
		return keys[i].Name < keys[j].Name
	})
	return keys
}

// releaseConnectionSecret withdraws this release from ONE copy. Several
// releases, of several namespaces, may consume the same connection in the same
// target namespace and thus share a copy: it is deleted only when the LAST of
// them lets it go.
func (r *ReleaseReconciler) releaseConnectionSecret(op *releaseOperation, item *corev1.Secret) ReconcileError {
	wasConsumer := removeConnectionSecretConsumer(item, op.release)
	wasOwner := removeOwnerReference(item, op.release.UID)
	if !wasConsumer && !wasOwner {
		return nil // Not ours: it belongs to other releases
	}
	if len(connectionSecretConsumers(item.Annotations)) > 0 || len(item.OwnerReferences) > 0 {
		op.logger.V(1).Info("Releasing shared connection secret copy", "secret", item.Name, "namespace", item.Namespace)
		err := r.Update(op.ctx, item)
		if err != nil && !apierrors.IsNotFound(err) {
			return NewReconcileError(fmt.Errorf("unable to update secret '%s/%s': %w", item.Namespace, item.Name, err), false, "ConnectionSecret")
		}
		return nil
	}
	op.logger.V(0).Info("Deleting connection secret copy", "secret", item.Name, "namespace", item.Namespace)
	err := r.Delete(op.ctx, item)
	if err != nil && !apierrors.IsNotFound(err) {
		return NewReconcileError(fmt.Errorf("unable to delete secret '%s/%s': %w", item.Namespace, item.Name, err), false, "ConnectionSecret")
	}
	return nil
}

// deleteConnectionSecretCopies drops every copy of this release. Called from
// the finalizer of the release, the single deletion path.
// Nothing is kept, and the index locates the copies of a release wherever they
// landed, so a copy left in a namespace the release no longer targets is
// collected here too. The explicit deletion also makes the outcome
// deterministic for the copies an ownerReference would have covered (and works
// in envtest, where the kube garbage collector does not run).
func (r *ReleaseReconciler) deleteConnectionSecretCopies(op *releaseOperation) error {
	scope := connections.ScopeOf(op.release)
	reconcileError := r.dropConnectionSecrets(op, nil, []string{scope.ConsumerNamespace, scope.ReleaseNamespace})
	if reconcileError != nil {
		return reconcileError.GetBaseError()
	}
	return nil
}

// connectionSecretConsumers reads back the consumer list of a copy.
func connectionSecretConsumers(annotations map[string]string) []string {
	value := annotations[ConnectionSecretConsumersAnnotation]
	if value == "" {
		return nil
	}
	consumers := make([]string, 0, 1)
	for _, entry := range strings.Split(value, ",") {
		entry = strings.TrimSpace(entry)
		if entry != "" {
			consumers = append(consumers, entry)
		}
	}
	return consumers
}

// setConnectionSecretConsumers writes the consumer list back, sorted: map and
// list orders are not stable, and a value moving on its own would rewrite every
// copy on every reconcile.
func setConnectionSecretConsumers(secret *corev1.Secret, consumers []string) {
	if len(consumers) == 0 {
		delete(secret.Annotations, ConnectionSecretConsumersAnnotation)
		return
	}
	sort.Strings(consumers)
	if secret.Annotations == nil {
		secret.Annotations = map[string]string{}
	}
	secret.Annotations[ConnectionSecretConsumersAnnotation] = strings.Join(consumers, ",")
}

// connectionSecretConsumerID identifies a consumer release in the annotation.
// Namespaced, as two releases of two namespaces may share a target namespace.
func connectionSecretConsumerID(release *kv1alpha1.Release) string {
	return release.Namespace + "/" + release.Name
}

func addConnectionSecretConsumer(secret *corev1.Secret, release *kv1alpha1.Release) {
	identifier := connectionSecretConsumerID(release)
	consumers := connectionSecretConsumers(secret.Annotations)
	for _, existing := range consumers {
		if existing == identifier {
			return
		}
	}
	setConnectionSecretConsumers(secret, append(consumers, identifier))
}

// removeConnectionSecretConsumer removes one consumer from a copy, and tells
// whether it was there.
func removeConnectionSecretConsumer(secret *corev1.Secret, release *kv1alpha1.Release) bool {
	identifier := connectionSecretConsumerID(release)
	consumers := connectionSecretConsumers(secret.Annotations)
	kept := make([]string, 0, len(consumers))
	found := false
	for _, existing := range consumers {
		if existing == identifier {
			found = true
			continue
		}
		kept = append(kept, existing)
	}
	if !found {
		return false
	}
	setConnectionSecretConsumers(secret, kept)
	return true
}

// removeOwnerReference removes one owner from an object, and tells whether it
// was there.
func removeOwnerReference(object metav1.Object, owner types.UID) bool {
	references := object.GetOwnerReferences()
	for idx := range references {
		if references[idx].UID != owner {
			continue
		}
		object.SetOwnerReferences(append(references[:idx:idx], references[idx+1:]...))
		return true
	}
	return false
}

// hashSecretData digests the content of a Secret. Keys are sorted: map
// iteration order is random in Go, and a digest changing on its own would
// rewrite every copy on every reconcile.
func hashSecretData(data map[string][]byte) string {
	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	digest := sha256.New()
	for _, key := range keys {
		digest.Write([]byte(key))
		digest.Write([]byte{0})
		digest.Write(data[key])
		digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))
}
