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
	"kubocd/internal/kuboschema"
	"strings"
	"testing"
)

// A default on a schema.context connectionRef is rejected: the name always
// comes from the Context and nothing would render the template.
func TestSetPackageRejectsContextRefDefault(t *testing.T) {
	pck := testPackage(t, nil) // groomed once by the helper, re-groomed by SetPackage
	pck.Schema = &PackageSchema{
		Context: kuboschema.KuboSchema{
			"properties": map[string]interface{}{
				"platform": map[string]interface{}{
					"properties": map[string]interface{}{
						"oidc": map[string]interface{}{
							"type":     kuboschema.ConnectionRefType,
							"contract": "oidc",
							"default":  "{{ .Context.platform.connections.oidc }}",
						},
					},
				},
			},
		},
	}
	container := &PckContainer{}
	err := container.SetPackage(pck, &Status{ApiVersion: "v1alpha1"}, "0.1.0@sha256:0123456789abcdef", nil)
	if err == nil || !strings.Contains(err.Error(), "context connectionRef") {
		t.Fatalf("expected a context-default rejection, got %v", err)
	}
}
