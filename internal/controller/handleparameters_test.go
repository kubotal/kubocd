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
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/configstore"
	"kubocd/internal/kubopackage"
	"kubocd/internal/kuboschema"
	"testing"
)

// Regression test: the templated connectionRef default rendering writes in
// place, and MergeMaps aliases the NESTED maps of the cached package
// DefaultParameters. Without a deep copy, the first release would overwrite
// the cached default template with ITS resolved name, contaminating every
// subsequent release of the same package.
func TestHandleParametersDoesNotContaminatePackageDefaults(t *testing.T) {
	template := "{{ .Context.platform.connections.oidc }}"
	pckContainer := &kubopackage.PckContainer{
		DefaultParameters: map[string]interface{}{
			// NESTED default: this is the aliasing case (a top-level default
			// would land in the new top-level map built by MergeMaps)
			"auth": map[string]interface{}{"oidcRef": template},
		},
		ParameterConnectionRefs: map[string]kuboschema.ConnectionRefInfo{
			"auth.oidcRef": {Path: "auth.oidcRef", Contract: "oidc", HasDefault: true},
		},
	}
	release := &kv1alpha1.Release{}
	store := configstore.New()

	contextFor := func(name string) map[string]interface{} {
		return map[string]interface{}{
			"platform": map[string]interface{}{
				"connections": map[string]interface{}{"oidc": name},
			},
		}
	}

	p1, err := HandleParameters(release, contextFor("keycloak-a"), store, pckContainer)
	if err != nil {
		t.Fatalf("HandleParameters failed: %v", err)
	}
	if got := p1["auth"].(map[string]interface{})["oidcRef"]; got != "keycloak-a" {
		t.Fatalf("first release: expected keycloak-a, got %v", got)
	}
	if got := pckContainer.DefaultParameters["auth"].(map[string]interface{})["oidcRef"]; got != template {
		t.Fatalf("package cache contaminated: default is now %v", got)
	}
	p2, err := HandleParameters(release, contextFor("keycloak-b"), store, pckContainer)
	if err != nil {
		t.Fatalf("HandleParameters failed: %v", err)
	}
	if got := p2["auth"].(map[string]interface{})["oidcRef"]; got != "keycloak-b" {
		t.Fatalf("second release: expected keycloak-b, got %v (contaminated by the first one)", got)
	}
}
