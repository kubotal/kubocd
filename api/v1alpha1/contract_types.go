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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ContractSpec defines the typed schema of a class of connection.
// A Contract is referenced by Connections (and by packages, through 'connectionRef'
// parameters or 'exposes' stanza) to validate the shape of the exchanged values.
type ContractSpec struct {

	// Short description. Single line only
	// +kubebuilder:validation:Optional
	Description string `json:"description,omitempty"`

	// Values is the schema of the Connection spec.values content.
	// Fields are defined directly under this node, in the KuboCD schema dialect
	// (same as package schema.parameters, without any 'properties' wrapper).
	// +kubebuilder:validation:Optional
	Values *apiextensionsv1.JSON `json:"values,omitempty"`

	// Secret is the schema of the keys expected in the Secret referenced by the
	// Connection spec.secretRef. Same dialect as Values. Informative: the content
	// of the Secret itself is never read by the controller.
	// +kubebuilder:validation:Optional
	Secret *apiextensionsv1.JSON `json:"secret,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Cluster,shortName=ctr;kcontract
// +kubebuilder:printcolumn:name="Description",type=string,JSONPath=`.spec.description`
// +kubebuilder:printcolumn:name="Age",type="date",JSONPath=".metadata.creationTimestamp"

// Contract is the Schema for the contracts API.
// It carries no status, as there is no controller acting on it.
type Contract struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec ContractSpec `json:"spec,omitempty"`
}

// +kubebuilder:object:root=true

// ContractList contains a list of Contract.
type ContractList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Contract `json:"items"`
}

func init() {
	SchemeBuilder.Register(&Contract{}, &ContractList{})
}
