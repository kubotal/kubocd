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
	"testing"

	fluxv2 "github.com/fluxcd/helm-controller/api/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func populateTestHelmRelease(t *testing.T, specPatch map[string]interface{}) *fluxv2.HelmRelease {
	t.Helper()
	module := &kubopackage.Module{Name: "main"}
	pckContainer := &kubopackage.PckContainer{
		Status: &kubopackage.Status{
			ChartByModule: map[string]kubopackage.ChartRef{
				"main": {Name: "dummy", Version: "1.0.0"},
			},
		},
	}
	rendered := &kubopackage.Rendered{
		ModuleRenderedByName: map[string]*kubopackage.ModuleRendered{
			"main": {
				Values:          map[string]interface{}{"replicas": 1},
				TargetNamespace: "apps",
				Enabled:         true,
				SpecPatch:       specPatch,
			},
		},
	}
	release := &kv1alpha1.Release{
		ObjectMeta: metav1.ObjectMeta{Name: "rel", Namespace: "default"},
	}
	helmRelease := &fluxv2.HelmRelease{}
	helmRelease.SetName("rel-main")
	helmRelease.SetNamespace("default")
	err := PopulateHelmRelease(helmRelease, release, pckContainer, rendered, "kcd-rel", module,
		map[string]string{"main": "rel-main"}, configstore.New())
	if err != nil {
		t.Fatalf("PopulateHelmRelease failed: %v", err)
	}
	return helmRelease
}

// The Flux default on upgrade is 'Skip': without an explicit policy, no chart
// deployed by KuboCD would ever see its CRDs updated.
func TestHelmReleaseConvergesCrdsOnUpgrade(t *testing.T) {
	helmRelease := populateTestHelmRelease(t, nil)
	if helmRelease.Spec.Install == nil || helmRelease.Spec.Install.CRDs != fluxv2.Create {
		t.Errorf("install.crds must be 'Create', got %+v", helmRelease.Spec.Install)
	}
	if helmRelease.Spec.Upgrade == nil || helmRelease.Spec.Upgrade.CRDs != fluxv2.CreateReplace {
		t.Errorf("upgrade.crds must be 'CreateReplace', got %+v", helmRelease.Spec.Upgrade)
	}
}

// The policy is a DEFAULT: a package setting its own install stanza must keep
// it, and keep the crds policy along with it.
func TestHelmReleaseCrdsPolicySurvivesSpecPatch(t *testing.T) {
	helmRelease := populateTestHelmRelease(t, map[string]interface{}{
		"install": map[string]interface{}{"createNamespace": true},
	})
	if helmRelease.Spec.Install == nil || !helmRelease.Spec.Install.CreateNamespace {
		t.Fatalf("the package patch must be applied, got %+v", helmRelease.Spec.Install)
	}
	if helmRelease.Spec.Install.CRDs != fluxv2.Create {
		t.Errorf("install.crds must survive a package patch, got %v", helmRelease.Spec.Install.CRDs)
	}
	if helmRelease.Spec.Upgrade == nil || helmRelease.Spec.Upgrade.CRDs != fluxv2.CreateReplace {
		t.Errorf("upgrade.crds must survive a package patch, got %+v", helmRelease.Spec.Upgrade)
	}
}
