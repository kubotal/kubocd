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

package kubopackage

import (
	"fmt"
	"kubocd/internal/misc"
	"kubocd/internal/tmpl"
	"strings"

	"sigs.k8s.io/yaml"
)

// KcdTemplateExposes A template where the expected result is a list of exposes.
// May be a []interface{} (with templated values inside) or a string rendering
// to a list (allowing one Connection per element of a parameter, for instance).
type KcdTemplateExposes interface{}

// ExposeSecretRef references the Secret carrying the credentials of an
// exposed connection.
type ExposeSecretRef struct {
	Name string `json:"name"`
}

// RenderedExpose is one element of the package 'exposes' stanza, after
// rendering in the scope of the producer release.
type RenderedExpose struct {
	// Name suffix of the created Connection. Optional: a single nameless expose
	// leads to a Connection named after the release itself.
	Name string `json:"name,omitempty"`
	// Contract the created Connection implements. Required.
	Contract string `json:"contract"`
	// Values of the created Connection. Fully resolved in the producer scope.
	Values map[string]interface{} `json:"values,omitempty"`
	// SecretRef of the created Connection, if any.
	SecretRef *ExposeSecretRef `json:"secretRef,omitempty"`
}

// ConnectionName is the name of the Connection created for this expose:
// the release name itself for a nameless expose, '<release>-<name>' otherwise.
func (e *RenderedExpose) ConnectionName(releaseName string) string {
	if e.Name == "" {
		return releaseName
	}
	return fmt.Sprintf("%s-%s", releaseName, e.Name)
}

// renderExposes renders the whole 'exposes' stanza against the producer release
// model and validates its shape.
func renderExposes(template tmpl.Tmpl, model map[string]interface{}) ([]RenderedExpose, error) {
	txt, err := template.RenderToText(model)
	if err != nil {
		return nil, fmt.Errorf("could not render 'exposes' template: %w", err)
	}
	exposes := make([]RenderedExpose, 0)
	if strings.TrimSpace(txt) == "" {
		return exposes, nil
	}
	err = yaml.UnmarshalStrict([]byte(txt), &exposes)
	if err != nil {
		return nil, fmt.Errorf("could not parse rendered 'exposes' as a list: %w (%s)", err, txt)
	}
	names := make(map[string]bool)
	for idx := range exposes {
		expose := &exposes[idx]
		if expose.Contract == "" {
			return nil, fmt.Errorf("exposes[%d]: 'contract' is required", idx)
		}
		if expose.Name != "" && !misc.ValidateK8sName(expose.Name) {
			return nil, fmt.Errorf("exposes[%d]: invalid 'name' '%s'", idx, expose.Name)
		}
		if expose.SecretRef != nil && expose.SecretRef.Name == "" {
			return nil, fmt.Errorf("exposes[%d]: 'secretRef.name' must not be empty", idx)
		}
		if names[expose.Name] {
			if expose.Name == "" {
				return nil, fmt.Errorf("exposes[%d]: only one nameless expose is allowed", idx)
			}
			return nil, fmt.Errorf("exposes[%d]: duplicate expose name '%s'", idx, expose.Name)
		}
		names[expose.Name] = true
	}
	return exposes, nil
}
