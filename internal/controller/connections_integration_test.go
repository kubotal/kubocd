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
	"fmt"
	kubocdv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/connections"

	fluxv2 "github.com/fluxcd/helm-controller/api/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/yaml"
)

// Integration tests of the Connections model, covering the acceptance
// criteria 2 to 8 (criterion 1 lives in the webhook suite, criteria 3/4 also
// have unit-level coverage in internal/connections).

const producerPackage = `
apiVersion: v1alpha1
name: pkga
tag: 0.1.0
modules:
  - name: main
    source:
      helmRepository:
        url: https://charts.example.com
        chart: dummy
        version: 1.0.0
    values:
      dummy: value
exposes:
  - contract: database-server
    values:
      engine: postgresql
      host: "{{ .Release.metadata.name }}.{{ .Release.metadata.namespace }}.svc"
      port: 5432
    secretRef:
      name: "{{ .Release.metadata.name }}-creds"
`

const consumerPackage = `
apiVersion: v1alpha1
name: pkgb
tag: 0.1.0
schema:
  parameters:
    properties:
      metadataDb:
        type: connectionRef
        contract: database-server
        required: true
  context:
    properties:
      platform:
        properties:
          connections:
            properties:
              oidc:
                type: connectionRef
                contract: oidc
                required: true
          raw:
            type: string
modules:
  - name: main
    source:
      helmRepository:
        url: https://charts.example.com
        chart: dummy
        version: 1.0.0
    values:
      db:
        host: "{{ .Parameters.metadataDb.values.host }}"
        port: "{{ .Parameters.metadataDb.values.port }}"
        secretName: "{{ .Parameters.metadataDb.secret.name }}"
        secretNamespace: "{{ .Parameters.metadataDb.secret.namespace }}"
      oidc:
        issuerUri: "{{ .Context.platform.connections.oidc.values.issuerUri }}"
      raw: "{{ .Context.platform.raw }}"
`

const multiExposesPackage = `
apiVersion: v1alpha1
name: pkgmulti
tag: 0.1.0
modules:
  - name: main
    source:
      helmRepository:
        url: https://charts.example.com
        chart: dummy
        version: 1.0.0
exposes:
  - name: server
    contract: database-server
    values:
      engine: postgresql
      host: "{{ .Release.metadata.name }}-rw.svc"
      port: 5432
  - name: metrics
    contract: catalog
    values:
      name: "{{ .Release.metadata.name }}-metrics"
`

const templatedExposesPackage = `
apiVersion: v1alpha1
name: pkglist
tag: 0.1.0
schema:
  parameters:
    properties:
      catalogs:
        items:
          type: string
modules:
  - name: main
    source:
      helmRepository:
        url: https://charts.example.com
        chart: dummy
        version: 1.0.0
exposes: |
  {{- range .Parameters.catalogs }}
  - name: {{ . }}
    contract: catalog
    values:
      name: {{ . }}
  {{- end }}
`

const templatedDefaultPackage = `
apiVersion: v1alpha1
name: pkgdef
tag: 0.1.0
schema:
  parameters:
    properties:
      oidcRef:
        type: connectionRef
        contract: oidc
        required: true
        default: "{{ .Context.platform.connections.oidc }}"
modules:
  - name: main
    source:
      helmRepository:
        url: https://charts.example.com
        chart: dummy
        version: 1.0.0
    values:
      issuerUri: "{{ .Parameters.oidcRef.values.issuerUri }}"
`

func createContract(name string, values string) {
	contract := &kubocdv1alpha1.Contract{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       kubocdv1alpha1.ContractSpec{},
	}
	if values != "" {
		contract.Spec.Values = &apiextensionsv1.JSON{Raw: []byte(values)}
	}
	err := k8sClient.Create(ctx, contract)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		Expect(err).NotTo(HaveOccurred())
	}
}

func createTestContracts() {
	createContract("database-server", `{
		"engine": {"type": "string", "required": true},
		"host":   {"type": "string", "required": true},
		"port":   {"type": "integer", "required": true}
	}`)
	createContract("oidc", `{
		"issuerUri": {"type": "string", "required": true}
	}`)
	createContract("catalog", `{
		"name": {"type": "string", "required": true}
	}`)
}

// createReadyContext creates a Context resource and waits for it to be READY.
func createReadyContext(name string, content string) {
	kcontext := &kubocdv1alpha1.Context{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: kubocdv1alpha1.ContextSpec{
			Context: &apiextensionsv1.JSON{Raw: []byte(content)},
		},
	}
	err := k8sClient.Create(ctx, kcontext)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		Expect(err).NotTo(HaveOccurred())
	}
	Eventually(func() kubocdv1alpha1.ContextPhase {
		fetched := &kubocdv1alpha1.Context{}
		_ = k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, fetched)
		return fetched.Status.Phase
	}, "10s", "100ms").Should(Equal(kubocdv1alpha1.ContextPhaseReady))
}

// createOidcConnection creates (or RESETS) the autonomous 'keycloak' oidc
// Connection. The reset matters: some specs mutate its values, and a shared
// fixture left polluted would leak into the following specs.
func createOidcConnection() {
	issuerUri := "https://kc.example.com"
	spec := kubocdv1alpha1.ConnectionSpec{
		Contract: "oidc",
		Values:   &apiextensionsv1.JSON{Raw: []byte(fmt.Sprintf(`{"issuerUri": %q}`, issuerUri))},
	}
	existing := &kubocdv1alpha1.Connection{}
	err := k8sClient.Get(ctx, types.NamespacedName{Name: "keycloak", Namespace: "default"}, existing)
	if err == nil {
		existing.Spec = spec
		Expect(k8sClient.Update(ctx, existing)).To(Succeed())
		return
	}
	Expect(apierrors.IsNotFound(err)).To(BeTrue())
	connection := &kubocdv1alpha1.Connection{
		ObjectMeta: metav1.ObjectMeta{Name: "keycloak", Namespace: "default"},
		Spec:       spec,
	}
	Expect(k8sClient.Create(ctx, connection)).To(Succeed())
}

func createRelease(name, repository string, parameters string, contexts ...string) {
	createReleaseInTargetNamespace(name, repository, parameters, "", contexts...)
}

// createReleaseInTargetNamespace creates a release in the 'default' namespace,
// deploying in targetNamespace (empty: where it is declared).
func createReleaseInTargetNamespace(name, repository string, parameters string, targetNamespace string, contexts ...string) {
	release := &kubocdv1alpha1.Release{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: kubocdv1alpha1.ReleaseSpec{
			Package: kubocdv1alpha1.PackageSourceSpec{
				Repository: repository,
				Tag:        testPackageTag,
			},
			TargetNamespace: targetNamespace,
		},
	}
	if parameters != "" {
		release.Spec.Parameters = &apiextensionsv1.JSON{Raw: []byte(parameters)}
	}
	for _, contextName := range contexts {
		release.Spec.Contexts = append(release.Spec.Contexts, kubocdv1alpha1.NamespacedName{Name: contextName})
	}
	Expect(k8sClient.Create(ctx, release)).To(Succeed())
}

// createProducerRelease creates the credentials Secret the pkga 'exposes'
// stanza points at, then the release itself. Without that Secret the published
// Connection has no valid credentials, and its consumers stay gated.
func createProducerRelease(name string) {
	createSecret("default", name+"-creds", map[string]string{"username": "u", "password": "p"})
	createRelease(name, "test.local/packages/pkga", "")
}

func releasePhase(name string) func() kubocdv1alpha1.ReleasePhase {
	return func() kubocdv1alpha1.ReleasePhase {
		fetched := &kubocdv1alpha1.Release{}
		_ = k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, fetched)
		return fetched.Status.Phase
	}
}

func deleteRelease(name string) {
	release := &kubocdv1alpha1.Release{}
	err := k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, release)
	if apierrors.IsNotFound(err) {
		return
	}
	Expect(err).NotTo(HaveOccurred())
	Expect(k8sClient.Delete(ctx, release)).To(Succeed())
	Eventually(func() bool {
		err := k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, &kubocdv1alpha1.Release{})
		return apierrors.IsNotFound(err)
	}, "10s", "100ms").Should(BeTrue())
}

// helmReleaseValues fetches the values of the HelmRelease generated for the
// 'main' module of a release.
func helmReleaseValues(releaseName string) (map[string]interface{}, error) {
	helmRelease := &fluxv2.HelmRelease{}
	err := k8sClient.Get(ctx, types.NamespacedName{Name: releaseName + "-main", Namespace: "default"}, helmRelease)
	if err != nil {
		return nil, err
	}
	values := make(map[string]interface{})
	err = yaml.Unmarshal(helmRelease.Spec.Values.Raw, &values)
	if err != nil {
		return nil, err
	}
	return values, nil
}

func getConnection(name string) (*kubocdv1alpha1.Connection, error) {
	connection := &kubocdv1alpha1.Connection{}
	err := k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, connection)
	return connection, err
}

// getSecret returns nil when the Secret is absent, so specs can wait on its
// disappearance without juggling with the error.
func getSecret(namespace string, name string) *corev1.Secret {
	secret := &corev1.Secret{}
	err := k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: namespace}, secret)
	if err != nil {
		return nil
	}
	return secret
}

var _ = Describe("Connections model", func() {

	BeforeEach(func() {
		createTestContracts()
		registerTestPackage("test.local/packages/pkga", producerPackage)
		registerTestPackage("test.local/packages/pkgb", consumerPackage)
		registerTestPackage("test.local/packages/pkgmulti", multiExposesPackage)
		registerTestPackage("test.local/packages/pkglist", templatedExposesPackage)
		registerTestPackage("test.local/packages/pkgdef", templatedDefaultPackage)
	})

	// ---------------------------------------------------------------- Criterion 2: exposes
	Describe("Producer 'exposes' stanza", func() {

		It("should create the Connection with rendered values, ownerReference and readiness, and GC it on release deletion", func() {
			createProducerRelease("prod1")
			defer deleteRelease("prod1")
			Eventually(releasePhase("prod1"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			connection, err := getConnection("prod1")
			Expect(err).NotTo(HaveOccurred())
			By("checking values are rendered in the producer scope")
			values := map[string]interface{}{}
			Expect(yaml.Unmarshal(connection.Spec.Values.Raw, &values)).To(Succeed())
			Expect(values["host"]).To(Equal("prod1.default.svc"))
			Expect(values["engine"]).To(Equal("postgresql"))
			Expect(connection.Spec.SecretRef.Name).To(Equal("prod1-creds"))
			Expect(connection.Spec.Contract).To(Equal("database-server"))
			By("checking the ownerReference points to the release")
			controllerRef := metav1.GetControllerOf(connection)
			Expect(controllerRef).NotTo(BeNil())
			Expect(controllerRef.Kind).To(Equal("Release"))
			Expect(controllerRef.Name).To(Equal("prod1"))
			By("checking the Ready condition reflects the producer readiness")
			Eventually(func() bool {
				connection, err := getConnection("prod1")
				return err == nil && connection.IsReady()
			}, "10s", "100ms").Should(BeTrue())

			By("checking the Connection is deleted with the release")
			deleteRelease("prod1")
			Eventually(func() bool {
				_, err := getConnection("prod1")
				return apierrors.IsNotFound(err)
			}, "10s", "100ms").Should(BeTrue())
		})

		It("should create one Connection per expose, named <release>-<name>", func() {
			createRelease("prod2", "test.local/packages/pkgmulti", "")
			defer deleteRelease("prod2")
			Eventually(releasePhase("prod2"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			server, err := getConnection("prod2-server")
			Expect(err).NotTo(HaveOccurred())
			Expect(server.Spec.Contract).To(Equal("database-server"))
			metrics, err := getConnection("prod2-metrics")
			Expect(err).NotTo(HaveOccurred())
			Expect(metrics.Spec.Contract).To(Equal("catalog"))
		})

		It("should support a templated exposes list (one Connection per parameter element)", func() {
			createRelease("prod3", "test.local/packages/pkglist", `{"catalogs": ["sales", "hr"]}`)
			defer deleteRelease("prod3")
			Eventually(releasePhase("prod3"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			for _, catalog := range []string{"sales", "hr"} {
				connection, err := getConnection("prod3-" + catalog)
				Expect(err).NotTo(HaveOccurred())
				values := map[string]interface{}{}
				Expect(yaml.Unmarshal(connection.Spec.Values.Raw, &values)).To(Succeed())
				Expect(values["name"]).To(Equal(catalog))
			}
		})
	})

	// ------------------------------------- Criteria 3, 4: consumer resolution in the data model
	Describe("Consumer resolution", func() {

		BeforeEach(func() {
			createReadyContext("ctx-full", `{"platform": {"connections": {"oidc": "keycloak"}, "raw": "rawvalue"}}`)
			createOidcConnection()
		})

		It("should substitute connectionRef parameters and declared context variables, keeping raw variables untouched", func() {
			createProducerRelease("prodx")
			defer deleteRelease("prodx")
			Eventually(releasePhase("prodx"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			createRelease("cons1", "test.local/packages/pkgb", `{"metadataDb": {"ref": {"name": "prodx"}}}`, "ctx-full")
			defer deleteRelease("cons1")
			Eventually(releasePhase("cons1"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			values, err := helmReleaseValues("cons1")
			Expect(err).NotTo(HaveOccurred())
			db := values["db"].(map[string]interface{})
			Expect(db["host"]).To(Equal("prodx.default.svc"), "connection values must be visible in .Parameters")
			Expect(db["port"]).To(Equal("5432"))
			Expect(db["secretName"]).To(Equal("prodx-creds"), "the connection secretRef must be the effective secret")
			oidc := values["oidc"].(map[string]interface{})
			Expect(oidc["issuerUri"]).To(Equal("https://kc.example.com"), "declared context variables must be substituted")
			Expect(values["raw"]).To(Equal("rawvalue"), "non-declared context variables must stay raw strings")
		})

		It("should honor the secretRef precedence (reference override wins over the Connection one)", func() {
			createProducerRelease("prody")
			defer deleteRelease("prody")
			Eventually(releasePhase("prody"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			createRelease("cons2", "test.local/packages/pkgb",
				`{"metadataDb": {"ref": {"name": "prody"}, "secretRef": {"name": "my-own-creds"}}}`, "ctx-full")
			defer deleteRelease("cons2")
			Eventually(releasePhase("cons2"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			values, err := helmReleaseValues("cons2")
			Expect(err).NotTo(HaveOccurred())
			Expect(values["db"].(map[string]interface{})["secretName"]).To(Equal("my-own-creds"))
		})

		It("should fail clearly when the referenced connection implements another contract", func() {
			// 'keycloak' implements 'oidc', not 'database-server'
			createRelease("cons3", "test.local/packages/pkgb", `{"metadataDb": "keycloak"}`, "ctx-full")
			defer deleteRelease("cons3")
			Eventually(releasePhase("cons3"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseError))
		})

		It("should fail before any rendering when a required context connection name is absent", func() {
			createReadyContext("ctx-nooidc", `{"platform": {"connections": {}, "raw": "rawvalue"}}`)
			createRelease("cons4", "test.local/packages/pkgb", `{"metadataDb": "whatever"}`, "ctx-nooidc")
			defer deleteRelease("cons4")
			Eventually(releasePhase("cons4"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseError))
			// No module has been rendered: no HelmRelease
			_, err := helmReleaseValues("cons4")
			Expect(apierrors.IsNotFound(err)).To(BeTrue())
		})

		It("should render a templated connectionRef default against the Context", func() {
			createRelease("cons5", "test.local/packages/pkgdef", "", "ctx-full")
			defer deleteRelease("cons5")
			Eventually(releasePhase("cons5"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			values, err := helmReleaseValues("cons5")
			Expect(err).NotTo(HaveOccurred())
			Expect(values["issuerUri"]).To(Equal("https://kc.example.com"))
		})
	})

	// ---------------------------------------------------------------- Criteria 5, 8: gating + e2e
	Describe("Gating and end-to-end scenario", func() {

		BeforeEach(func() {
			createReadyContext("ctx-full", `{"platform": {"connections": {"oidc": "keycloak"}, "raw": "rawvalue"}}`)
			createOidcConnection()
		})

		It("should hold the consumer until the producer is READY, then unblock automatically", func() {
			By("deploying the consumer BEFORE the producer")
			createRelease("consg", "test.local/packages/pkgb", `{"metadataDb": {"ref": {"name": "prodg"}}}`, "ctx-full")
			defer deleteRelease("consg")
			Eventually(releasePhase("consg"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseWaitConnections))
			fetched := &kubocdv1alpha1.Release{}
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "consg", Namespace: "default"}, fetched)).To(Succeed())
			Expect(fetched.Status.MissingConnections).To(ContainSubstring("prodg"))

			By("deploying the producer, with its helm release held not-ready")
			simulator.setHelmHold("default", "prodg-main", true)
			createProducerRelease("prodg")
			defer deleteRelease("prodg")

			By("checking the connection exists but the consumer still waits (producer not READY)")
			Eventually(func() bool {
				_, err := getConnection("prodg")
				return err == nil
			}, "20s", "100ms").Should(BeTrue())
			Consistently(releasePhase("consg"), "3s", "200ms").Should(Equal(kubocdv1alpha1.ReleasePhaseWaitConnections))

			By("letting the producer go READY: the consumer must unblock automatically")
			simulator.setHelmHold("default", "prodg-main", false)
			Eventually(releasePhase("prodg"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))
			Eventually(releasePhase("consg"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			By("checking the consumer rendered the right values")
			values, err := helmReleaseValues("consg")
			Expect(err).NotTo(HaveOccurred())
			Expect(values["db"].(map[string]interface{})["host"]).To(Equal("prodg.default.svc"))
			Expect(values["oidc"].(map[string]interface{})["issuerUri"]).To(Equal("https://kc.example.com"))

			By("modifying the consumed oidc connection: the consumer must be re-reconciled")
			connection, err := getConnection("keycloak")
			Expect(err).NotTo(HaveOccurred())
			connection.Spec.Values = &apiextensionsv1.JSON{Raw: []byte(`{"issuerUri": "https://kc2.example.com"}`)}
			Expect(k8sClient.Update(ctx, connection)).To(Succeed())
			Eventually(func() interface{} {
				values, err := helmReleaseValues("consg")
				if err != nil {
					return nil
				}
				return values["oidc"].(map[string]interface{})["issuerUri"]
			}, "20s", "100ms").Should(Equal("https://kc2.example.com"))
		})

		It("should restore a lost Ready condition on a held producer, whatever the other conditions say", func() {
			By("deploying the producer with its helm release held not-ready")
			simulator.setHelmHold("default", "prodr-main", true)
			createProducerRelease("prodr")
			defer deleteRelease("prodr")
			defer simulator.setHelmHold("default", "prodr-main", false)
			Eventually(conditionStatusOf("prodr", kubocdv1alpha1.ConnectionConditionReady), "20s", "100ms").
				Should(Equal(metav1.ConditionFalse))
			Eventually(conditionStatusOf("prodr", kubocdv1alpha1.ConnectionConditionSecretValid), "20s", "100ms").
				Should(Equal(metav1.ConditionTrue))

			By("dropping the Ready condition, as a status write lost to the connection controller would")
			connection, err := getConnection("prodr")
			Expect(err).NotTo(HaveOccurred())
			meta.RemoveStatusCondition(&connection.Status.Conditions, kubocdv1alpha1.ConnectionConditionReady)
			Expect(connection.Status.Conditions).NotTo(BeEmpty(), "the connection controller conditions must remain")
			Expect(k8sClient.Status().Update(ctx, connection)).To(Succeed())

			By("checking the producer puts it back: an absent Ready no longer blocks, so leaving it out publishes an undeployed service")
			Eventually(conditionStatusOf("prodr", kubocdv1alpha1.ConnectionConditionReady), "20s", "100ms").
				Should(Equal(metav1.ConditionFalse))

			By("checking a consumer of it stays gated")
			createRelease("consr", "test.local/packages/pkgb", `{"metadataDb": {"ref": {"name": "prodr"}}}`, "ctx-full")
			defer deleteRelease("consr")
			Eventually(releasePhase("consr"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseWaitConnections))
			Consistently(releasePhase("consr"), "3s", "200ms").Should(Equal(kubocdv1alpha1.ReleasePhaseWaitConnections))
		})
	})

	// ---------------------------------------------------------------- Criterion 6: watch
	Describe("Watch on consumed connections", func() {

		BeforeEach(func() {
			createReadyContext("ctx-full", `{"platform": {"connections": {"oidc": "keycloak"}, "raw": "rawvalue"}}`)
			createOidcConnection()
		})

		It("should re-reconcile the consumer when an autonomous connection values change", func() {
			external := &kubocdv1alpha1.Connection{
				ObjectMeta: metav1.ObjectMeta{Name: "extdb", Namespace: "default"},
				Spec: kubocdv1alpha1.ConnectionSpec{
					Contract: "database-server",
					Values:   &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "ext.local", "port": 5432}`)},
				},
			}
			Expect(k8sClient.Create(ctx, external)).To(Succeed())

			createRelease("consw", "test.local/packages/pkgb", `{"metadataDb": "extdb"}`, "ctx-full")
			defer deleteRelease("consw")
			Eventually(releasePhase("consw"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))
			values, err := helmReleaseValues("consw")
			Expect(err).NotTo(HaveOccurred())
			Expect(values["db"].(map[string]interface{})["host"]).To(Equal("ext.local"))

			By("updating the connection values")
			Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "extdb", Namespace: "default"}, external)).To(Succeed())
			external.Spec.Values = &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "ext2.local", "port": 5432}`)}
			Expect(k8sClient.Update(ctx, external)).To(Succeed())
			Eventually(func() interface{} {
				values, err := helmReleaseValues("consw")
				if err != nil {
					return nil
				}
				return values["db"].(map[string]interface{})["host"]
			}, "20s", "100ms").Should(Equal("ext2.local"))
		})
	})

	// ---------------------------------------------------------------- Criterion 7: multi-instance
	Describe("Multiple instances of the same package", func() {

		BeforeEach(func() {
			createReadyContext("ctx-full", `{"platform": {"connections": {"oidc": "keycloak"}, "raw": "rawvalue"}}`)
			createOidcConnection()
		})

		It("should publish one distinct Connection per release, consumable separately", func() {
			createProducerRelease("inst1")
			defer deleteRelease("inst1")
			createProducerRelease("inst2")
			defer deleteRelease("inst2")
			Eventually(releasePhase("inst1"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))
			Eventually(releasePhase("inst2"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			By("two distinct connections exist, with instance-specific values")
			for _, name := range []string{"inst1", "inst2"} {
				connection, err := getConnection(name)
				Expect(err).NotTo(HaveOccurred())
				values := map[string]interface{}{}
				Expect(yaml.Unmarshal(connection.Spec.Values.Raw, &values)).To(Succeed())
				Expect(values["host"]).To(Equal(name + ".default.svc"))
			}

			By("two consumers can target each instance separately")
			createRelease("consa", "test.local/packages/pkgb", `{"metadataDb": "inst1"}`, "ctx-full")
			defer deleteRelease("consa")
			createRelease("consb", "test.local/packages/pkgb", `{"metadataDb": "inst2"}`, "ctx-full")
			defer deleteRelease("consb")
			Eventually(releasePhase("consa"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))
			Eventually(releasePhase("consb"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

			valuesA, err := helmReleaseValues("consa")
			Expect(err).NotTo(HaveOccurred())
			valuesB, err := helmReleaseValues("consb")
			Expect(err).NotTo(HaveOccurred())
			Expect(valuesA["db"].(map[string]interface{})["host"]).To(Equal("inst1.default.svc"))
			Expect(valuesB["db"].(map[string]interface{})["host"]).To(Equal("inst2.default.svc"))
		})
	})
})

// ------------------------------------- Review fixes: prune, conflict, cluster
var _ = Describe("Exposed connections lifecycle (review fixes)", func() {

	BeforeEach(func() {
		createTestContracts()
		registerTestPackage("test.local/packages/pkga", producerPackage)
		registerTestPackage("test.local/packages/pkgb", consumerPackage)
		registerTestPackage("test.local/packages/pkglist", templatedExposesPackage)
	})

	It("should prune the Connection of a removed expose", func() {
		createRelease("prodprune", "test.local/packages/pkglist", `{"catalogs": ["alpha", "beta"]}`)
		defer deleteRelease("prodprune")
		Eventually(releasePhase("prodprune"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))
		for _, name := range []string{"prodprune-alpha", "prodprune-beta"} {
			_, err := getConnection(name)
			Expect(err).NotTo(HaveOccurred())
		}
		By("removing one element of the templated exposes list")
		fetched := &kubocdv1alpha1.Release{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "prodprune", Namespace: "default"}, fetched)).To(Succeed())
		fetched.Spec.Parameters = &apiextensionsv1.JSON{Raw: []byte(`{"catalogs": ["alpha"]}`)}
		Expect(k8sClient.Update(ctx, fetched)).To(Succeed())
		Eventually(func() bool {
			_, err := getConnection("prodprune-beta")
			return apierrors.IsNotFound(err)
		}, "20s", "100ms").Should(BeTrue(), "the removed expose must be pruned")
		_, err := getConnection("prodprune-alpha")
		Expect(err).NotTo(HaveOccurred(), "the kept expose must survive the prune")
	})

	It("should put the producer in ERROR when the exposed name is squatted by a not-owned Connection", func() {
		squatter := &kubocdv1alpha1.Connection{
			ObjectMeta: metav1.ObjectMeta{Name: "prodsquat", Namespace: "default"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract: "database-server",
				Values:   &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "x", "port": 1}`)},
			},
		}
		Expect(k8sClient.Create(ctx, squatter)).To(Succeed())
		defer func() { _ = k8sClient.Delete(ctx, squatter) }()

		createRelease("prodsquat", "test.local/packages/pkga", "")
		defer deleteRelease("prodsquat")
		Eventually(releasePhase("prodsquat"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseError))
	})

	It("should consume a ClusterConnection through a local copy of its secret", func() {
		createReadyContext("ctx-full", `{"platform": {"connections": {"oidc": "keycloak"}, "raw": "rawvalue"}}`)
		createOidcConnection()
		createNamespace("platform-secrets")
		createSecret("platform-secrets", "extdb-creds", map[string]string{"username": "corp", "password": "s3cr3t"})
		clusterConn := &kubocdv1alpha1.ClusterConnection{
			ObjectMeta: metav1.ObjectMeta{Name: "extdb-global"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  "database-server",
				Values:    &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "db.corp.global", "port": 5432}`)},
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: "extdb-creds", Namespace: "platform-secrets"},
			},
		}
		err := k8sClient.Create(ctx, clusterConn)
		if err != nil {
			Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
		}

		createRelease("consccl", "test.local/packages/pkgb", `{"metadataDb": "extdb-global"}`, "ctx-full")
		defer deleteRelease("consccl")
		Eventually(releasePhase("consccl"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

		copyName := connections.SecretCopyName(connections.Key{Name: "extdb-global"})
		values, err := helmReleaseValues("consccl")
		Expect(err).NotTo(HaveOccurred())
		db := values["db"].(map[string]interface{})
		Expect(db["host"]).To(Equal("db.corp.global"))
		Expect(db["secretName"]).To(Equal(copyName),
			"a Pod only mounts Secrets of its own namespace: the consumer must get the copy")
		Expect(db["secretNamespace"]).To(Equal("default"))

		By("checking the copy carries the source content and is owned by the consumer")
		copied := getSecret("default", copyName)
		Expect(copied).NotTo(BeNil())
		Expect(string(copied.Data["password"])).To(Equal("s3cr3t"))
		Expect(copied.Annotations[ConnectionSecretSourceAnnotation]).To(Equal("platform-secrets/extdb-creds"))
		Expect(copied.OwnerReferences).To(HaveLen(1))
		Expect(copied.OwnerReferences[0].Name).To(Equal("consccl"))
		Expect(copied.OwnerReferences[0].Kind).To(Equal("Release"))
		hash := copied.Annotations[ConnectionSecretHashAnnotation]
		Expect(hash).NotTo(BeEmpty())

		By("rotating the source credentials: the copy must follow")
		createSecret("platform-secrets", "extdb-creds", map[string]string{"username": "corp", "password": "rotated"})
		Eventually(func() string {
			rotated := getSecret("default", copyName)
			if rotated == nil {
				return ""
			}
			return string(rotated.Data["password"])
		}, "20s", "200ms").Should(Equal("rotated"))
		Expect(getSecret("default", copyName).Annotations[ConnectionSecretHashAnnotation]).NotTo(Equal(hash),
			"the digest of the copied content must change with the content")

		By("deleting the consumer: its copy must go with it")
		deleteRelease("consccl")
		Eventually(func() *corev1.Secret {
			return getSecret("default", copyName)
		}, "20s", "200ms").Should(BeNil())
		Expect(getSecret("platform-secrets", "extdb-creds")).NotTo(BeNil(), "the SOURCE must never be touched")

		_ = k8sClient.Delete(ctx, clusterConn)
	})

	It("should share one copy between two consumers and keep it until the last of them is gone", func() {
		createReadyContext("ctx-full", `{"platform": {"connections": {"oidc": "keycloak"}, "raw": "rawvalue"}}`)
		createOidcConnection()
		createNamespace("platform-secrets")
		createSecret("platform-secrets", "shared-creds", map[string]string{"username": "u", "password": "p"})
		clusterConn := &kubocdv1alpha1.ClusterConnection{
			ObjectMeta: metav1.ObjectMeta{Name: "shared-global"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  "database-server",
				Values:    &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "db.shared.global", "port": 5432}`)},
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: "shared-creds", Namespace: "platform-secrets"},
			},
		}
		err := k8sClient.Create(ctx, clusterConn)
		if err != nil {
			Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
		}
		defer func() { _ = k8sClient.Delete(ctx, clusterConn) }()

		createRelease("cshare1", "test.local/packages/pkgb", `{"metadataDb": "shared-global"}`, "ctx-full")
		defer deleteRelease("cshare1")
		createRelease("cshare2", "test.local/packages/pkgb", `{"metadataDb": "shared-global"}`, "ctx-full")
		defer deleteRelease("cshare2")
		Eventually(releasePhase("cshare1"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))
		Eventually(releasePhase("cshare2"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

		copyName := connections.SecretCopyName(connections.Key{Name: "shared-global"})
		Eventually(func() int {
			copied := getSecret("default", copyName)
			if copied == nil {
				return 0
			}
			return len(copied.OwnerReferences)
		}, "20s", "200ms").Should(Equal(2), "both consumers must own the single copy of their namespace")

		By("deleting one consumer: the copy survives for the other one")
		deleteRelease("cshare1")
		Eventually(func() int {
			copied := getSecret("default", copyName)
			if copied == nil {
				return 0
			}
			return len(copied.OwnerReferences)
		}, "20s", "200ms").Should(Equal(1))
		Expect(getSecret("default", copyName)).NotTo(BeNil())

		By("deleting the last consumer: the copy goes")
		deleteRelease("cshare2")
		Eventually(func() *corev1.Secret {
			return getSecret("default", copyName)
		}, "20s", "200ms").Should(BeNil())
	})

	// Review fix: consumer transitions after first READY
	It("should flip a READY consumer back to WAIT_CONNECTIONS when its connection disappears", func() {
		createReadyContext("ctx-full", `{"platform": {"connections": {"oidc": "keycloak"}, "raw": "rawvalue"}}`)
		createOidcConnection()
		ephemeral := &kubocdv1alpha1.Connection{
			ObjectMeta: metav1.ObjectMeta{Name: "ephemeraldb", Namespace: "default"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract: "database-server",
				Values:   &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "eph.local", "port": 5432}`)},
			},
		}
		Expect(k8sClient.Create(ctx, ephemeral)).To(Succeed())

		createRelease("consflip", "test.local/packages/pkgb", `{"metadataDb": "ephemeraldb"}`, "ctx-full")
		defer deleteRelease("consflip")
		Eventually(releasePhase("consflip"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

		By("deleting the consumed connection")
		Expect(k8sClient.Delete(ctx, ephemeral)).To(Succeed())
		Eventually(releasePhase("consflip"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseWaitConnections))
	})

	// Review fix: a created (or fixed) Contract re-triggers erroring releases
	It("should recover from a missing Contract once it is created", func() {
		createReadyContext("ctx-full", `{"platform": {"connections": {"oidc": "keycloak"}, "raw": "rawvalue"}}`)
		createOidcConnection()
		lateConn := &kubocdv1alpha1.Connection{
			ObjectMeta: metav1.ObjectMeta{Name: "latedb", Namespace: "default"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract: "database-server",
				Values:   &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "late.local", "port": 5432}`)},
			},
		}
		err := k8sClient.Create(ctx, lateConn)
		if err != nil {
			Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
		}
		By("deleting the Contract the connection depends on")
		contract := &kubocdv1alpha1.Contract{ObjectMeta: metav1.ObjectMeta{Name: "database-server"}}
		Expect(k8sClient.Delete(ctx, contract)).To(Succeed())

		createRelease("conslate", "test.local/packages/pkgb", `{"metadataDb": "latedb"}`, "ctx-full")
		defer deleteRelease("conslate")
		Eventually(releasePhase("conslate"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseError))

		By("recreating the Contract: the release must recover")
		createTestContracts()
		Eventually(releasePhase("conslate"), "30s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))
		_ = k8sClient.Delete(ctx, lateConn)
	})
})

// ------------------------- Secret copies when the target namespace is elsewhere
// The namespace of the Release object and the one its pods run in are two
// distinct things as soon as spec.targetNamespace is set. A copy is only usable
// in the second one.
var _ = Describe("Connection secret copies in a target namespace", func() {

	BeforeEach(func() {
		createTestContracts()
		registerTestPackage("test.local/packages/pkgb", consumerPackage)
		createReadyContext("ctx-full", `{"platform": {"connections": {"oidc": "keycloak"}, "raw": "rawvalue"}}`)
		createOidcConnection()
		createNamespace("platform-secrets")
	})

	// createTargetClusterConnection publishes a ClusterConnection whose
	// credentials live in 'platform-secrets', out of reach of any consumer pod.
	createTargetClusterConnection := func(name string) *kubocdv1alpha1.ClusterConnection {
		createSecret("platform-secrets", name+"-creds", map[string]string{"username": "u", "password": "p"})
		clusterConn := &kubocdv1alpha1.ClusterConnection{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  "database-server",
				Values:    &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "db.corp.global", "port": 5432}`)},
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: name + "-creds", Namespace: "platform-secrets"},
			},
		}
		err := k8sClient.Create(ctx, clusterConn)
		if err != nil {
			Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
		}
		return clusterConn
	}

	It("should copy the secret in the target namespace, where the pods can mount it", func() {
		clusterConn := createTargetClusterConnection("tgtdb-global")
		defer func() { _ = k8sClient.Delete(ctx, clusterConn) }()
		createNamespace("consumer-alpha")

		createReleaseInTargetNamespace("constgt", "test.local/packages/pkgb", `{"metadataDb": "tgtdb-global"}`, "consumer-alpha", "ctx-full")
		defer deleteRelease("constgt")
		Eventually(releasePhase("constgt"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

		copyName := connections.SecretCopyName(connections.Key{Name: "tgtdb-global"})
		values, err := helmReleaseValues("constgt")
		Expect(err).NotTo(HaveOccurred())
		db := values["db"].(map[string]interface{})
		Expect(db["secretName"]).To(Equal(copyName))
		Expect(db["secretNamespace"]).To(Equal("consumer-alpha"),
			"secret.namespace must be the namespace the workload runs in")

		By("checking the copy is in the target namespace, and nowhere else")
		copied := getSecret("consumer-alpha", copyName)
		Expect(copied).NotTo(BeNil(), "the copy must land where the pods are")
		Expect(string(copied.Data["password"])).To(Equal("p"))
		Expect(getSecret("default", copyName)).To(BeNil(),
			"a copy next to the Release object would be mounted by nobody")

		By("checking the bookkeeping replacing the ownerReference across namespaces")
		Expect(copied.OwnerReferences).To(BeEmpty(),
			"an ownerReference does not cross namespaces: it would make the copy an orphan")
		Expect(copied.Annotations[ConnectionSecretConsumersAnnotation]).To(Equal("default/constgt"))

		By("deleting the consumer: its copy must go with it")
		deleteRelease("constgt")
		Eventually(func() *corev1.Secret {
			return getSecret("consumer-alpha", copyName)
		}, "20s", "200ms").Should(BeNil())
		Expect(getSecret("platform-secrets", "tgtdb-global-creds")).NotTo(BeNil(), "the SOURCE must never be touched")
	})

	It("should share the copy of a target namespace and drop it with the last consumer", func() {
		clusterConn := createTargetClusterConnection("shrdb-global")
		defer func() { _ = k8sClient.Delete(ctx, clusterConn) }()
		createNamespace("consumer-beta")

		createReleaseInTargetNamespace("ctshare1", "test.local/packages/pkgb", `{"metadataDb": "shrdb-global"}`, "consumer-beta", "ctx-full")
		defer deleteRelease("ctshare1")
		createReleaseInTargetNamespace("ctshare2", "test.local/packages/pkgb", `{"metadataDb": "shrdb-global"}`, "consumer-beta", "ctx-full")
		defer deleteRelease("ctshare2")
		Eventually(releasePhase("ctshare1"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))
		Eventually(releasePhase("ctshare2"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

		copyName := connections.SecretCopyName(connections.Key{Name: "shrdb-global"})
		consumersOfCopy := func() string {
			copied := getSecret("consumer-beta", copyName)
			if copied == nil {
				return ""
			}
			return copied.Annotations[ConnectionSecretConsumersAnnotation]
		}
		Eventually(consumersOfCopy, "20s", "200ms").Should(Equal("default/ctshare1,default/ctshare2"),
			"both consumers must be recorded on the single copy of their target namespace")

		By("deleting one consumer: the copy survives for the other one")
		deleteRelease("ctshare1")
		Eventually(consumersOfCopy, "20s", "200ms").Should(Equal("default/ctshare2"))
		Expect(getSecret("consumer-beta", copyName)).NotTo(BeNil())

		By("deleting the last consumer: the copy goes")
		deleteRelease("ctshare2")
		Eventually(func() *corev1.Secret {
			return getSecret("consumer-beta", copyName)
		}, "20s", "200ms").Should(BeNil())
	})

	It("should move the copy when the target namespace changes, leaving no credentials behind", func() {
		clusterConn := createTargetClusterConnection("movdb-global")
		defer func() { _ = k8sClient.Delete(ctx, clusterConn) }()
		createNamespace("consumer-from")
		createNamespace("consumer-to")

		createReleaseInTargetNamespace("consmov", "test.local/packages/pkgb", `{"metadataDb": "movdb-global"}`, "consumer-from", "ctx-full")
		defer deleteRelease("consmov")
		Eventually(releasePhase("consmov"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

		copyName := connections.SecretCopyName(connections.Key{Name: "movdb-global"})
		Eventually(func() *corev1.Secret {
			return getSecret("consumer-from", copyName)
		}, "20s", "200ms").ShouldNot(BeNil())

		By("moving the release to another target namespace")
		release := &kubocdv1alpha1.Release{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "consmov", Namespace: "default"}, release)).To(Succeed())
		release.Spec.TargetNamespace = "consumer-to"
		Expect(k8sClient.Update(ctx, release)).To(Succeed())

		By("checking the copy follows the pods")
		Eventually(func() *corev1.Secret {
			return getSecret("consumer-to", copyName)
		}, "20s", "200ms").ShouldNot(BeNil())

		By("checking nothing is left in the former one: these are corporate credentials")
		Eventually(func() *corev1.Secret {
			return getSecret("consumer-from", copyName)
		}, "20s", "200ms").Should(BeNil(),
			"a copy left in the former target namespace is a credentials leak nobody watches anymore")
	})

	It("should not deadlock when the target namespace does not exist yet", func() {
		// createNamespace: true has the HelmRelease create the target namespace.
		// The copy is attempted BEFORE that HelmRelease exists, so refusing to
		// go further until the namespace is there is a deadlock: the namespace
		// is precisely what the HelmRelease we are not creating would create.
		clusterConn := createTargetClusterConnection("latedb-global")
		defer func() { _ = k8sClient.Delete(ctx, clusterConn) }()

		createReleaseInTargetNamespace("conslate", "test.local/packages/pkgb", `{"metadataDb": "latedb-global"}`, "consumer-late", "ctx-full")
		defer deleteRelease("conslate")

		By("checking the release still deploys, so its namespace can come to exist")
		Eventually(func() error {
			_, err := helmReleaseValues("conslate")
			return err
		}, "20s", "200ms").Should(Succeed(), "the HelmRelease is what creates the missing namespace")
		Consistently(releasePhase("conslate"), "3s", "200ms").ShouldNot(Equal(kubocdv1alpha1.ReleasePhaseError))

		By("creating the namespace, as the helm install would: the copy must land")
		createNamespace("consumer-late")
		copyName := connections.SecretCopyName(connections.Key{Name: "latedb-global"})
		Eventually(func() *corev1.Secret {
			return getSecret("consumer-late", copyName)
		}, "40s", "200ms").ShouldNot(BeNil(), "the copy must be retried once its namespace exists")
		Eventually(releasePhase("conslate"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))
	})
})
