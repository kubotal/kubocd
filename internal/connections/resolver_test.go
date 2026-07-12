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
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/kubopackage"
	"kubocd/internal/kuboschema"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := kv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme failed: %v", err)
	}
	return scheme
}

func databaseContract() *kv1alpha1.Contract {
	return &kv1alpha1.Contract{
		ObjectMeta: metav1.ObjectMeta{Name: "database-server"},
		Spec: kv1alpha1.ContractSpec{
			Values: &apiextensionsv1.JSON{Raw: []byte(`{
				"engine": {"type": "string", "required": true},
				"host":   {"type": "string", "required": true},
				"port":   {"type": "integer", "required": true}
			}`)},
		},
	}
}

func pgConnection(conditions []metav1.Condition) *kv1alpha1.Connection {
	return &kv1alpha1.Connection{
		ObjectMeta: metav1.ObjectMeta{Name: "cnpg-postgresql", Namespace: "default"},
		Spec: kv1alpha1.ConnectionSpec{
			Contract:  "database-server",
			Values:    &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "db.local", "port": 5432}`)},
			SecretRef: &kv1alpha1.ConnectionSecretRef{Name: "pg-creds"},
		},
		Status: kv1alpha1.ConnectionStatus{Conditions: conditions},
	}
}

func pckWithRefs(paramRefs, contextRefs map[string]kuboschema.ConnectionRefInfo) *kubopackage.PckContainer {
	if paramRefs == nil {
		paramRefs = map[string]kuboschema.ConnectionRefInfo{}
	}
	if contextRefs == nil {
		contextRefs = map[string]kuboschema.ConnectionRefInfo{}
	}
	return &kubopackage.PckContainer{
		ParameterConnectionRefs: paramRefs,
		ContextConnectionRefs:   contextRefs,
	}
}

func newFakeClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objects...).Build()
}

var dbParamRefs = map[string]kuboschema.ConnectionRefInfo{
	"metadataDb": {Path: "metadataDb", Contract: "database-server", Required: true},
}

func TestResolveParameterRef(t *testing.T) {
	c := newFakeClient(t, databaseContract(), pgConnection(nil))
	resolution, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": map[string]interface{}{
			"ref": map[string]interface{}{"name": "cnpg-postgresql"},
		}},
	)
	if err != nil {
		t.Fatalf("ResolveForRelease failed: %v", err)
	}
	if len(resolution.Waiting) != 0 {
		t.Fatalf("expected no waiting, got %v", resolution.Waiting)
	}
	resolved, ok := resolution.Parameters["metadataDb"].(map[string]interface{})
	if !ok {
		t.Fatalf("metadataDb not substituted: %v", resolution.Parameters)
	}
	values := resolved["values"].(map[string]interface{})
	if values["host"] != "db.local" || values["engine"] != "postgresql" {
		t.Errorf("bad values: %v", values)
	}
	secret := resolved["secret"].(map[string]interface{})
	if secret["name"] != "pg-creds" || secret["namespace"] != "default" {
		t.Errorf("bad secret: %v", secret)
	}
	if len(resolution.WatchKeys) != 1 || resolution.WatchKeys[0] != (Key{Namespace: "default", Name: "cnpg-postgresql"}) {
		t.Errorf("bad watch keys: %v", resolution.WatchKeys)
	}
}

func TestResolveSecretRefPrecedence(t *testing.T) {
	c := newFakeClient(t, databaseContract(), pgConnection(nil))
	resolution, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": map[string]interface{}{
			"ref":       map[string]interface{}{"name": "cnpg-postgresql"},
			"secretRef": map[string]interface{}{"name": "my-own-creds"},
		}},
	)
	if err != nil {
		t.Fatalf("ResolveForRelease failed: %v", err)
	}
	secret := resolution.Parameters["metadataDb"].(map[string]interface{})["secret"].(map[string]interface{})
	if secret["name"] != "my-own-creds" {
		t.Errorf("secretRef of the reference must take precedence, got %v", secret)
	}
}

func TestResolveByNameString(t *testing.T) {
	c := newFakeClient(t, databaseContract(), pgConnection(nil))
	resolution, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": "cnpg-postgresql"},
	)
	if err != nil {
		t.Fatalf("ResolveForRelease failed: %v", err)
	}
	resolved := resolution.Parameters["metadataDb"].(map[string]interface{})
	if resolved["namespace"] != "default" {
		t.Errorf("expected resolution in the release namespace, got %v", resolved)
	}
}

func TestResolveFallbackToClusterConnection(t *testing.T) {
	clusterConn := &kv1alpha1.ClusterConnection{
		ObjectMeta: metav1.ObjectMeta{Name: "cnpg-postgresql"},
		Spec: kv1alpha1.ConnectionSpec{
			Contract: "database-server",
			Values:   &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "db.global", "port": 5432}`)},
		},
	}
	c := newFakeClient(t, databaseContract(), clusterConn)
	resolution, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": "cnpg-postgresql"},
	)
	if err != nil {
		t.Fatalf("ResolveForRelease failed: %v", err)
	}
	resolved := resolution.Parameters["metadataDb"].(map[string]interface{})
	if resolved["namespace"] != "" {
		t.Errorf("expected a cluster connection (empty namespace), got %v", resolved)
	}
	if resolved["values"].(map[string]interface{})["host"] != "db.global" {
		t.Errorf("bad values: %v", resolved)
	}
}

func TestResolveMissingConnectionGates(t *testing.T) {
	c := newFakeClient(t, databaseContract())
	resolution, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": "cnpg-postgresql"},
	)
	if err != nil {
		t.Fatalf("a missing connection must gate, not fail: %v", err)
	}
	if len(resolution.Waiting) != 1 {
		t.Fatalf("expected 1 waiting entry, got %v", resolution.Waiting)
	}
	// Both candidates (namespaced + cluster) must be watched
	if len(resolution.WatchKeys) != 2 {
		t.Fatalf("expected 2 watch keys, got %v", resolution.WatchKeys)
	}
	// The raw reference must be left as-is
	if resolution.Parameters["metadataDb"] != "cnpg-postgresql" {
		t.Errorf("raw reference should be untouched while waiting, got %v", resolution.Parameters["metadataDb"])
	}
}

func TestResolveNotReadyConnectionGates(t *testing.T) {
	notReady := []metav1.Condition{{
		Type:               kv1alpha1.ConnectionConditionReady,
		Status:             metav1.ConditionFalse,
		Reason:             "ProducerNotReady",
		LastTransitionTime: metav1.Now(),
	}}
	c := newFakeClient(t, databaseContract(), pgConnection(notReady))
	resolution, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": "cnpg-postgresql"},
	)
	if err != nil {
		t.Fatalf("a not-ready connection must gate, not fail: %v", err)
	}
	if len(resolution.Waiting) != 1 || resolution.Waiting[0] != "default:cnpg-postgresql" {
		t.Fatalf("expected waiting on default:cnpg-postgresql, got %v", resolution.Waiting)
	}
}

func TestResolveContractMismatch(t *testing.T) {
	c := newFakeClient(t, databaseContract(), pgConnection(nil))
	refs := map[string]kuboschema.ConnectionRefInfo{
		"metadataDb": {Path: "metadataDb", Contract: "oidc", Required: true},
	}
	_, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(refs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": "cnpg-postgresql"},
	)
	if err == nil || !strings.Contains(err.Error(), "contract") {
		t.Fatalf("expected a contract mismatch error, got %v", err)
	}
}

func TestResolveUnknownContract(t *testing.T) {
	c := newFakeClient(t, pgConnection(nil)) // no Contract resource
	_, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": "cnpg-postgresql"},
	)
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected a contract-not-found error, got %v", err)
	}
}

func TestResolveNonConformingValues(t *testing.T) {
	badConn := pgConnection(nil)
	badConn.Spec.Values = &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql"}`)} // missing host, port
	c := newFakeClient(t, databaseContract(), badConn)
	_, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": "cnpg-postgresql"},
	)
	if err == nil || !strings.Contains(err.Error(), "conform") {
		t.Fatalf("expected a conformance error, got %v", err)
	}
}

func TestResolveContextVariable(t *testing.T) {
	oidcContract := &kv1alpha1.Contract{ObjectMeta: metav1.ObjectMeta{Name: "oidc"}}
	oidcConn := &kv1alpha1.Connection{
		ObjectMeta: metav1.ObjectMeta{Name: "keycloak", Namespace: "infra"},
		Spec: kv1alpha1.ConnectionSpec{
			Contract: "oidc",
			Values:   &apiextensionsv1.JSON{Raw: []byte(`{"issuerUri": "https://kc.example.com"}`)},
		},
	}
	c := newFakeClient(t, oidcContract, oidcConn)
	contextRefs := map[string]kuboschema.ConnectionRefInfo{
		"platform.connections.oidc": {Path: "platform.connections.oidc", Contract: "oidc", Required: true},
	}
	kcontext := map[string]interface{}{
		"platform": map[string]interface{}{
			"connections": map[string]interface{}{"oidc": "keycloak"},
			"other":       "untouched",
		},
	}
	// The release lives in 'infra', where the connection is
	resolution, err := ResolveForRelease(context.Background(), c, "infra", pckWithRefs(nil, contextRefs),
		kcontext, map[string]interface{}{})
	if err != nil {
		t.Fatalf("ResolveForRelease failed: %v", err)
	}
	platform := resolution.Context["platform"].(map[string]interface{})
	oidc := platform["connections"].(map[string]interface{})["oidc"].(map[string]interface{})
	if oidc["values"].(map[string]interface{})["issuerUri"] != "https://kc.example.com" {
		t.Errorf("context variable not substituted: %v", oidc)
	}
	if platform["other"] != "untouched" {
		t.Errorf("non-declared variable must stay untouched: %v", platform)
	}
	// The original context must not be mutated
	if _, isMap := kcontext["platform"].(map[string]interface{})["connections"].(map[string]interface{})["oidc"].(string); !isMap {
		t.Errorf("original context has been mutated")
	}
}

func TestResolveContextVariableRequiredAbsent(t *testing.T) {
	c := newFakeClient(t)
	contextRefs := map[string]kuboschema.ConnectionRefInfo{
		"platform.connections.oidc": {Path: "platform.connections.oidc", Contract: "oidc", Required: true},
	}
	_, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(nil, contextRefs),
		map[string]interface{}{}, map[string]interface{}{})
	if err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("expected a required error, got %v", err)
	}
}

func TestResolveContextVariableOptionalAbsent(t *testing.T) {
	c := newFakeClient(t)
	contextRefs := map[string]kuboschema.ConnectionRefInfo{
		"platform.connections.monitoring": {Path: "platform.connections.monitoring", Contract: "prometheus"},
	}
	resolution, err := ResolveForRelease(context.Background(), c, "default", pckWithRefs(nil, contextRefs),
		map[string]interface{}{}, map[string]interface{}{})
	if err != nil {
		t.Fatalf("ResolveForRelease failed: %v", err)
	}
	if len(resolution.Waiting) != 0 {
		t.Fatalf("expected no waiting, got %v", resolution.Waiting)
	}
}

func TestConsumerStore(t *testing.T) {
	store := NewConsumerStore()
	relB := types.NamespacedName{Namespace: "default", Name: "b"}
	relC := types.NamespacedName{Namespace: "default", Name: "c"}
	keyA := Key{Namespace: "default", Name: "a"}
	keyCluster := Key{Name: "global"}
	store.SetConsumed(relB, []Key{keyA, keyCluster})
	store.SetConsumed(relC, []Key{keyA})
	if len(store.GetConsumers(keyA)) != 2 {
		t.Fatalf("expected 2 consumers of keyA")
	}
	if len(store.GetConsumers(keyCluster)) != 1 {
		t.Fatalf("expected 1 consumer of keyCluster")
	}
	// Replacing the consumed set removes stale interests
	store.SetConsumed(relB, []Key{keyCluster})
	if len(store.GetConsumers(keyA)) != 1 {
		t.Fatalf("expected 1 consumer of keyA after update")
	}
	store.UnRegister(relC)
	if len(store.GetConsumers(keyA)) != 0 {
		t.Fatalf("expected no consumer of keyA after unregister")
	}
}

func TestResolveSecretNamespaceSemantics(t *testing.T) {
	// Connection in 'infra', consumer release in 'apps', override secret owned by the consumer
	conn := pgConnection(nil)
	conn.Namespace = "infra"
	c := newFakeClient(t, databaseContract(), conn)
	resolution, err := ResolveForRelease(context.Background(), c, "apps", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": map[string]interface{}{
			"ref":       map[string]interface{}{"name": "cnpg-postgresql", "namespace": "infra"},
			"secretRef": map[string]interface{}{"name": "my-own-creds"},
		}},
	)
	if err != nil {
		t.Fatalf("ResolveForRelease failed: %v", err)
	}
	secret := resolution.Parameters["metadataDb"].(map[string]interface{})["secret"].(map[string]interface{})
	if secret["name"] != "my-own-creds" || secret["namespace"] != "apps" {
		t.Errorf("a consumer override lives in the CONSUMER namespace, got %v", secret)
	}
	// Without override: the connection secret lives in the connection namespace
	resolution, err = ResolveForRelease(context.Background(), c, "apps", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": map[string]interface{}{
			"ref": map[string]interface{}{"name": "cnpg-postgresql", "namespace": "infra"},
		}},
	)
	if err != nil {
		t.Fatalf("ResolveForRelease failed: %v", err)
	}
	secret = resolution.Parameters["metadataDb"].(map[string]interface{})["secret"].(map[string]interface{})
	if secret["name"] != "pg-creds" || secret["namespace"] != "infra" {
		t.Errorf("a connection secret lives in the connection namespace, got %v", secret)
	}
}

func TestResolveClusterConnectionSecretNamespace(t *testing.T) {
	clusterConn := &kv1alpha1.ClusterConnection{
		ObjectMeta: metav1.ObjectMeta{Name: "corp-db"},
		Spec: kv1alpha1.ConnectionSpec{
			Contract:  "database-server",
			Values:    &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "db.corp", "port": 5432, "driver": "org.postgresql.Driver", "dbName": "corp"}`)},
			SecretRef: &kv1alpha1.ConnectionSecretRef{Name: "corp-db-creds", Namespace: "platform-secrets"},
		},
	}
	contract := databaseContract()
	contract.Spec.Values = &apiextensionsv1.JSON{Raw: []byte(`{
		"engine": {"type": "string", "required": true},
		"host":   {"type": "string", "required": true},
		"port":   {"type": "integer", "required": true},
		"driver": {"type": "string"},
		"dbName": {"type": "string"}
	}`)}
	c := newFakeClient(t, contract, clusterConn)
	resolution, err := ResolveForRelease(context.Background(), c, "apps", pckWithRefs(dbParamRefs, nil),
		map[string]interface{}{},
		map[string]interface{}{"metadataDb": "corp-db"},
	)
	if err != nil {
		t.Fatalf("ResolveForRelease failed: %v", err)
	}
	secret := resolution.Parameters["metadataDb"].(map[string]interface{})["secret"].(map[string]interface{})
	if secret["name"] != "corp-db-creds" || secret["namespace"] != "platform-secrets" {
		t.Errorf("a ClusterConnection secret lives where its secretRef.namespace says, got %v", secret)
	}
}
