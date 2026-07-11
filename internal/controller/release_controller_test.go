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
	kubocdv1alpha1 "kubocd/api/v1alpha1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Smoke test of the envtest harness: a simple release goes READY through the
// whole simulated pipeline (OCIRepository -> artifact fetch -> HelmRepository
// -> HelmRelease), then is cleanly deleted.
var _ = Describe("Release Controller", func() {

	const simplePackage = `
apiVersion: v1alpha1
name: simple
tag: 0.1.0
modules:
  - name: main
    source:
      helmRepository:
        url: https://charts.example.com
        chart: dummy
        version: 1.0.0
    values:
      replicas: 1
`

	It("should deploy a simple release up to READY, then delete it", func() {
		registerTestPackage("test.local/packages/simple", "0.1.0", simplePackage)

		release := &kubocdv1alpha1.Release{
			ObjectMeta: metav1.ObjectMeta{Name: "smoke", Namespace: "default"},
			Spec: kubocdv1alpha1.ReleaseSpec{
				Package: kubocdv1alpha1.PackageSourceSpec{
					Repository: "test.local/packages/simple",
					Tag:        "0.1.0",
				},
			},
		}
		Expect(k8sClient.Create(ctx, release)).To(Succeed())

		fetched := &kubocdv1alpha1.Release{}
		Eventually(func() kubocdv1alpha1.ReleasePhase {
			_ = k8sClient.Get(ctx, types.NamespacedName{Name: "smoke", Namespace: "default"}, fetched)
			return fetched.Status.Phase
		}, "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

		Expect(k8sClient.Delete(ctx, fetched)).To(Succeed())
		Eventually(func() bool {
			err := k8sClient.Get(ctx, types.NamespacedName{Name: "smoke", Namespace: "default"}, &kubocdv1alpha1.Release{})
			return errors.IsNotFound(err)
		}, "10s", "100ms").Should(BeTrue())
	})
})
