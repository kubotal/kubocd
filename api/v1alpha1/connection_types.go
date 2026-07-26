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

package v1alpha1

import (
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ConnectionConditionReady is the condition type set on Connections managed by the
// controller (created from a package 'exposes' stanza). It reflects the readiness
// of the producer Release. An autonomous Connection (written by hand, no status)
// is always considered ready.
const ConnectionConditionReady = "Ready"

// ConnectionConditionSecretValid is written by the Connection controller: the
// Secret referenced by the connection exists and carries the keys declared by
// the Contract. Handing out credentials which are not there would only move the
// failure into the consumer pods, so this condition GATES consumption.
const ConnectionConditionSecretValid = "SecretValid"

// ConnectionConditionReachable is the outcome of the last TCP probe of the
// service. Deliberately NOT gating: a transient network failure must not put
// every consumer release of an otherwise valid connection back on hold.
const ConnectionConditionReachable = "Reachable"

// connectionGatingConditions lists the condition types a connection must satisfy
// to be consumable. See ConnectionReady.
var connectionGatingConditions = []string{ConnectionConditionReady, ConnectionConditionSecretValid}

// ConnectionSecretRef references the Secret carrying the credentials of a
// connection.
type ConnectionSecretRef struct {
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Namespace of the Secret. Only meaningful (and required) on a
	// ClusterConnection, which has no namespace of its own to resolve the
	// Secret in. Forbidden on a namespaced Connection, whose Secret always
	// lives in the Connection namespace (enforced by the admission webhook).
	// +kubebuilder:validation:Optional
	Namespace string `json:"namespace,omitempty"`
}

// ConnectionSpec defines a published access to a service.
// Values live in the spec: an autonomous (external) Connection is written by hand
// by an administrator, without any controller or status, and is always treated as ready.
type ConnectionSpec struct {

	// Contract is the name of the (cluster-scoped) Contract this connection implements.
	// spec.values is validated against it.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	Contract string `json:"contract"`

	// Short description. Single line only
	// +kubebuilder:validation:Optional
	Description string `json:"description,omitempty"`

	// Values are the NON-secret data of the connection. Final values only,
	// never placeholders. Validated against the Contract.
	// +kubebuilder:validation:Optional
	Values *apiextensionsv1.JSON `json:"values,omitempty"`

	// SecretRef references the Secret carrying the credentials for this connection.
	// For a namespaced Connection the Secret lives in the Connection namespace
	// (secretRef.namespace must be empty). For a ClusterConnection,
	// secretRef.namespace tells where the Secret lives and is required.
	// +kubebuilder:validation:Optional
	SecretRef *ConnectionSecretRef `json:"secretRef,omitempty"`
}

// ConnectionStatus defines the observed state of Connection.
// It is only written by the controller, for Connections created from a package
// 'exposes' stanza. Autonomous Connections have an empty status.
type ConnectionStatus struct {

	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// LastProbeTime is the time of the last reachability probe. Absent when the
	// connection carries nothing to probe (no host/port in its values).
	// +optional
	LastProbeTime *metav1.Time `json:"lastProbeTime,omitempty"`
}

// ConnectionReady returns the effective readiness of a connection, given its
// status conditions: an explicit AND over the gating conditions, each of them
// blocking only when it is PRESENT and not True.
// An ABSENT condition never blocks. That is what keeps an autonomous Connection
// (written by hand, no controller having reached it yet) consumable, and what
// allows a new non-gating condition to be introduced without flipping every
// connection of a live platform to not-ready in one go.
// Single source of truth: the resolver, the watch predicates and any tooling
// must use this function.
func ConnectionReady(conditions []metav1.Condition) bool {
	for _, conditionType := range connectionGatingConditions {
		condition := meta.FindStatusCondition(conditions, conditionType)
		if condition != nil && condition.Status != metav1.ConditionTrue {
			return false
		}
	}
	return true
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=conn;kconnection
// +kubebuilder:printcolumn:name="Contract",type=string,JSONPath=`.spec.contract`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Credentials",type=string,JSONPath=`.status.conditions[?(@.type=="SecretValid")].status`
// +kubebuilder:printcolumn:name="Reachable",type=string,JSONPath=`.status.conditions[?(@.type=="Reachable")].status`
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="Description",type=string,JSONPath=`.spec.description`

// Connection is the Schema for the connections API.
type Connection struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ConnectionSpec   `json:"spec,omitempty"`
	Status ConnectionStatus `json:"status,omitempty"`
}

func (in *Connection) IsReady() bool {
	return ConnectionReady(in.Status.Conditions)
}

// +kubebuilder:object:root=true

// ConnectionList contains a list of Connection.
type ConnectionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Connection `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=cconn;kclusterconnection
// +kubebuilder:printcolumn:name="Contract",type=string,JSONPath=`.spec.contract`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Credentials",type=string,JSONPath=`.status.conditions[?(@.type=="SecretValid")].status`
// +kubebuilder:printcolumn:name="Reachable",type=string,JSONPath=`.status.conditions[?(@.type=="Reachable")].status`
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="Description",type=string,JSONPath=`.spec.description`

// ClusterConnection is the cluster-scoped counterpart of Connection.
// Always autonomous (never created from an 'exposes' stanza).
type ClusterConnection struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ConnectionSpec   `json:"spec,omitempty"`
	Status ConnectionStatus `json:"status,omitempty"`
}

func (in *ClusterConnection) IsReady() bool {
	return ConnectionReady(in.Status.Conditions)
}

// +kubebuilder:object:root=true

// ClusterConnectionList contains a list of ClusterConnection.
type ClusterConnectionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ClusterConnection `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Connection{}, &ConnectionList{}, &ClusterConnection{}, &ClusterConnectionList{})
}
