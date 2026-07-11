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
	"strings"
	"testing"
)

func testPackage(t *testing.T, exposes KcdTemplateExposes) *Package {
	t.Helper()
	pck := &Package{
		ApiVersion: "v1alpha1",
		Name:       "testpck",
		Tag:        "0.1.0",
		Exposes:    exposes,
	}
	module := &Module{Name: "main"}
	module.Source.HelmRepository = &struct {
		Url     string `json:"url"`
		Chart   string `yaml:"chart" json:"chart"`
		Version string `json:"version,omitempty"`
	}{Url: "https://charts.example.com", Chart: "dummy", Version: "1.0.0"}
	pck.Modules = []*Module{module}
	err := pck.Groom(nil)
	if err != nil {
		t.Fatalf("Groom failed: %v", err)
	}
	return pck
}

func testModel(parameters map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"Context": map[string]interface{}{
			"platform": map[string]interface{}{
				"ingress": map[string]interface{}{"suffix": "example.com"},
			},
		},
		"Parameters": parameters,
		"Release": map[string]interface{}{
			"metadata": map[string]interface{}{"name": "trino1", "namespace": "default"},
			"spec": map[string]interface{}{
				"createNamespace": false,
				"targetNamespace": "default",
			},
		},
	}
}

func TestRenderExposesInProducerScope(t *testing.T) {
	pck := testPackage(t, []interface{}{
		map[string]interface{}{
			"contract": "trino",
			"values": map[string]interface{}{
				"uri": "trino://trino@{{ .Release.metadata.name }}.{{ .Context.platform.ingress.suffix }}",
			},
			"secretRef": map[string]interface{}{
				"name": "{{ .Release.metadata.name }}-creds",
			},
		},
	})
	rendered, err := pck.Render(testModel(map[string]interface{}{}))
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if len(rendered.Exposes) != 1 {
		t.Fatalf("expected 1 expose, got %d", len(rendered.Exposes))
	}
	expose := rendered.Exposes[0]
	if expose.Contract != "trino" {
		t.Errorf("bad contract: %s", expose.Contract)
	}
	if expose.Values["uri"] != "trino://trino@trino1.example.com" {
		t.Errorf("values not rendered in producer scope: %v", expose.Values)
	}
	if expose.SecretRef == nil || expose.SecretRef.Name != "trino1-creds" {
		t.Errorf("secretRef not rendered: %v", expose.SecretRef)
	}
	if expose.ConnectionName("trino1") != "trino1" {
		t.Errorf("nameless expose should use the release name, got %s", expose.ConnectionName("trino1"))
	}
}

func TestRenderExposesTemplatedList(t *testing.T) {
	pck := testPackage(t, `
{{- range .Parameters.catalogs }}
- name: {{ . }}
  contract: trino-catalog
  values:
    catalog: {{ . }}
{{- end }}
`)
	rendered, err := pck.Render(testModel(map[string]interface{}{
		"catalogs": []interface{}{"sales", "hr"},
	}))
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if len(rendered.Exposes) != 2 {
		t.Fatalf("expected 2 exposes, got %d", len(rendered.Exposes))
	}
	if rendered.Exposes[0].Name != "sales" || rendered.Exposes[0].Values["catalog"] != "sales" {
		t.Errorf("bad first expose: %+v", rendered.Exposes[0])
	}
	if rendered.Exposes[1].ConnectionName("trino1") != "trino1-hr" {
		t.Errorf("bad connection name: %s", rendered.Exposes[1].ConnectionName("trino1"))
	}
}

func TestRenderExposesEmpty(t *testing.T) {
	pck := testPackage(t, nil)
	rendered, err := pck.Render(testModel(map[string]interface{}{}))
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if len(rendered.Exposes) != 0 {
		t.Fatalf("expected no exposes, got %d", len(rendered.Exposes))
	}
}

func TestRenderExposesMissingContract(t *testing.T) {
	pck := testPackage(t, []interface{}{
		map[string]interface{}{"name": "x", "values": map[string]interface{}{"a": "b"}},
	})
	_, err := pck.Render(testModel(map[string]interface{}{}))
	if err == nil || !strings.Contains(err.Error(), "contract") {
		t.Fatalf("expected a contract error, got %v", err)
	}
}

func TestRenderExposesDuplicateNames(t *testing.T) {
	pck := testPackage(t, []interface{}{
		map[string]interface{}{"name": "x", "contract": "c"},
		map[string]interface{}{"name": "x", "contract": "c"},
	})
	_, err := pck.Render(testModel(map[string]interface{}{}))
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected a duplicate error, got %v", err)
	}
}

func TestRenderExposesSingleNamelessOnly(t *testing.T) {
	pck := testPackage(t, []interface{}{
		map[string]interface{}{"contract": "c"},
		map[string]interface{}{"contract": "c"},
	})
	_, err := pck.Render(testModel(map[string]interface{}{}))
	if err == nil || !strings.Contains(err.Error(), "nameless") {
		t.Fatalf("expected a nameless error, got %v", err)
	}
}
