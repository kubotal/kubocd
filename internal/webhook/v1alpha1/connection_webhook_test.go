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
	kubocdv1alpha1 "kubocd/api/v1alpha1"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

var _ = Describe("Connection Webhook", func() {

	const contractName = "database-server-wh"

	contract := func() *kubocdv1alpha1.Contract {
		return &kubocdv1alpha1.Contract{
			ObjectMeta: metav1.ObjectMeta{Name: contractName},
			Spec: kubocdv1alpha1.ContractSpec{
				Values: &apiextensionsv1.JSON{Raw: []byte(`{
					"engine": {"type": "string", "required": true},
					"host":   {"type": "string", "required": true},
					"port":   {"type": "integer", "required": true}
				}`)},
			},
		}
	}

	connection := func(name string, values string) *kubocdv1alpha1.Connection {
		return &kubocdv1alpha1.Connection{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract: contractName,
				Values:   &apiextensionsv1.JSON{Raw: []byte(values)},
			},
		}
	}

	BeforeEach(func() {
		c := contract()
		err := k8sClient.Create(ctx, c)
		Expect(err).NotTo(HaveOccurred())
	})

	AfterEach(func() {
		c := &kubocdv1alpha1.Contract{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Name: contractName}, c); err == nil {
			Expect(k8sClient.Delete(ctx, c)).To(Succeed())
		}
		conn := &kubocdv1alpha1.Connection{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Name: "conn-valid", Namespace: "default"}, conn); err == nil {
			Expect(k8sClient.Delete(ctx, conn)).To(Succeed())
		}
		cconn := &kubocdv1alpha1.ClusterConnection{}
		if err := k8sClient.Get(ctx, types.NamespacedName{Name: "cconn-valid"}, cconn); err == nil {
			Expect(k8sClient.Delete(ctx, cconn)).To(Succeed())
		}
	})

	It("should accept a valid autonomous Connection", func() {
		// Eventually: the webhook reads the Contract through the manager cache,
		// which may lag behind the direct client creation above.
		Eventually(func() error {
			return k8sClient.Create(ctx, connection("conn-valid", `{"engine": "postgresql", "host": "db.local", "port": 5432}`))
		}).Should(Succeed())
	})

	It("should reject a Connection with non-conforming values", func() {
		// Wait for the Contract to be visible from the webhook (a valid create succeeds)
		Eventually(func() error {
			return k8sClient.Create(ctx, connection("conn-valid", `{"engine": "postgresql", "host": "db.local", "port": 5432}`))
		}).Should(Succeed())
		By("missing required field")
		err := k8sClient.Create(ctx, connection("conn-invalid", `{"engine": "postgresql"}`))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("conform"))
		By("wrong type")
		err = k8sClient.Create(ctx, connection("conn-invalid", `{"engine": "postgresql", "host": "db.local", "port": "5432"}`))
		Expect(err).To(HaveOccurred())
		By("unknown extra field")
		err = k8sClient.Create(ctx, connection("conn-invalid", `{"engine": "postgresql", "host": "db.local", "port": 5432, "foo": "bar"}`))
		Expect(err).To(HaveOccurred())
	})

	It("should reject a Connection update introducing non-conforming values", func() {
		conn := connection("conn-valid", `{"engine": "postgresql", "host": "db.local", "port": 5432}`)
		Eventually(func() error {
			return k8sClient.Create(ctx, conn)
		}).Should(Succeed())
		conn.Spec.Values = &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql"}`)}
		err := k8sClient.Update(ctx, conn)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("conform"))
	})

	It("should reject a Connection referencing a non-existing Contract", func() {
		conn := connection("conn-no-contract", `{"engine": "postgresql", "host": "db.local", "port": 5432}`)
		conn.Spec.Contract = "does-not-exist"
		Consistently(func() error {
			return k8sClient.Create(ctx, conn)
		}, "2s", "500ms").ShouldNot(Succeed())
	})

	It("should validate ClusterConnections the same way", func() {
		valid := &kubocdv1alpha1.ClusterConnection{
			ObjectMeta: metav1.ObjectMeta{Name: "cconn-valid"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract: contractName,
				Values:   &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql", "host": "db.global", "port": 5432}`)},
			},
		}
		Eventually(func() error {
			return k8sClient.Create(ctx, valid)
		}).Should(Succeed())
		invalid := &kubocdv1alpha1.ClusterConnection{
			ObjectMeta: metav1.ObjectMeta{Name: "cconn-invalid"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract: contractName,
				Values:   &apiextensionsv1.JSON{Raw: []byte(`{"engine": "postgresql"}`)},
			},
		}
		err := k8sClient.Create(ctx, invalid)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("conform"))
	})
})

var _ = Describe("Connection Webhook - secretRef and values shape", func() {

	const shapeContract = "shape-contract-wh"

	BeforeEach(func() {
		contract := &kubocdv1alpha1.Contract{
			ObjectMeta: metav1.ObjectMeta{Name: shapeContract},
			Spec:       kubocdv1alpha1.ContractSpec{},
		}
		err := k8sClient.Create(ctx, contract)
		if err != nil {
			Expect(err.Error()).To(ContainSubstring("already exists"))
		}
	})

	It("should reject a namespaced Connection carrying secretRef.namespace", func() {
		conn := &kubocdv1alpha1.Connection{
			ObjectMeta: metav1.ObjectMeta{Name: "conn-badsecretns", Namespace: "default"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  shapeContract,
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: "creds", Namespace: "elsewhere"},
			},
		}
		err := k8sClient.Create(ctx, conn)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("secretRef.namespace is not allowed"))
	})

	It("should require secretRef.namespace on a ClusterConnection", func() {
		missing := &kubocdv1alpha1.ClusterConnection{
			ObjectMeta: metav1.ObjectMeta{Name: "cconn-nosecretns"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  shapeContract,
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: "creds"},
			},
		}
		err := k8sClient.Create(ctx, missing)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("secretRef.namespace is required"))

		valid := &kubocdv1alpha1.ClusterConnection{
			ObjectMeta: metav1.ObjectMeta{Name: "cconn-secretns"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  shapeContract,
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: "creds", Namespace: "platform-secrets"},
			},
		}
		Eventually(func() error { return k8sClient.Create(ctx, valid) }).Should(Succeed())
		Expect(k8sClient.Delete(ctx, valid)).To(Succeed())
	})

	It("should reject non-object values even without a Contract values schema", func() {
		conn := &kubocdv1alpha1.Connection{
			ObjectMeta: metav1.ObjectMeta{Name: "conn-badvalues", Namespace: "default"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract: shapeContract,
				Values:   &apiextensionsv1.JSON{Raw: []byte(`[1, 2, 3]`)},
			},
		}
		err := k8sClient.Create(ctx, conn)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("values must be an object"))
	})
})

var _ = Describe("Contract Webhook", func() {

	It("should accept a valid Contract (values and secret parsed)", func() {
		contract := &kubocdv1alpha1.Contract{
			ObjectMeta: metav1.ObjectMeta{Name: "valid-contract-wh"},
			Spec: kubocdv1alpha1.ContractSpec{
				Values: &apiextensionsv1.JSON{Raw: []byte(`{"host": {"type": "string", "required": true}}`)},
				Secret: &apiextensionsv1.JSON{Raw: []byte(`{"password": {"type": "string", "required": true}}`)},
			},
		}
		Eventually(func() error { return k8sClient.Create(ctx, contract) }).Should(Succeed())
		Expect(k8sClient.Delete(ctx, contract)).To(Succeed())
	})

	It("should reject a Contract with an invalid values schema", func() {
		contract := &kubocdv1alpha1.Contract{
			ObjectMeta: metav1.ObjectMeta{Name: "invalid-contract-wh"},
			Spec: kubocdv1alpha1.ContractSpec{
				Values: &apiextensionsv1.JSON{Raw: []byte(`{"host": {"type": "no-such-type"}}`)},
			},
		}
		err := k8sClient.Create(ctx, contract)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("invalid values schema"))
	})

	It("should reject a Contract with an invalid secret schema (previously never parsed)", func() {
		contract := &kubocdv1alpha1.Contract{
			ObjectMeta: metav1.ObjectMeta{Name: "invalid-secret-contract-wh"},
			Spec: kubocdv1alpha1.ContractSpec{
				Secret: &apiextensionsv1.JSON{Raw: []byte(`{"password": {"type": "string", "unknownAttr": true}}`)},
			},
		}
		err := k8sClient.Create(ctx, contract)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("invalid secret schema"))
	})

	It("should reject connectionRef inside a Contract schema", func() {
		contract := &kubocdv1alpha1.Contract{
			ObjectMeta: metav1.ObjectMeta{Name: "connref-contract-wh"},
			Spec: kubocdv1alpha1.ContractSpec{
				Values: &apiextensionsv1.JSON{Raw: []byte(`{"db": {"type": "connectionRef", "contract": "database-server"}}`)},
			},
		}
		err := k8sClient.Create(ctx, contract)
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("not allowed in a Contract schema"))
	})
})
