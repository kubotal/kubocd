/*
Copyright 2026 Kubotal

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

type ConnectionClassSpec struct {

	// Allow validation of the 'values' attribute on Release.output[x]
	// May be a JSON/openAPI schema or the kubocd simplified schema format.
	// +kubebuilder:validation:Optional
	Schema *apiextensionsv1.JSON `json:"schema,omitempty"`

	// If false, error in case of multiple providers on a binding
	// +kubebuilder:validation:Optional
	// Default: false
	AllowMultiple bool `json:"allowMultiple,omitempty"`

	// A human oriented description
	// +optional
	Description string `json:"description,omitempty"`
}

type ConnectionClassPhase string

const ConnectionClassPhaseReady = ConnectionClassPhase("READY")
const ConnectionClassPhaseError = ConnectionClassPhase("ERROR")

type ConnectionClassStatus struct {
	Phase ConnectionClassPhase `json:"phase"`
	// +optional
	Message string `json:"message"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster

type ConnectionClass struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              ConnectionClassSpec   `json:"spec,omitempty"`
	Status            ConnectionClassStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

type ConnectionClassList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ConnectionClass `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ConnectionClass{}, &ConnectionClassList{})
}
