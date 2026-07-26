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
	"context"
	"fmt"
	kubocdv1alpha1 "kubocd/api/v1alpha1"
	"net"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// stubDialer stands in for the network in the probe: the suite must not depend
// on a listener being bindable, nor on how the CI host resolves names.
type stubDialer struct {
	mutex     sync.Mutex
	reachable map[string]bool
	attempts  map[string]int
}

func newStubDialer() *stubDialer {
	return &stubDialer{
		reachable: make(map[string]bool),
		attempts:  make(map[string]int),
	}
}

func (d *stubDialer) setReachable(address string, reachable bool) {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	d.reachable[address] = reachable
}

func (d *stubDialer) attemptCount(address string) int {
	d.mutex.Lock()
	defer d.mutex.Unlock()
	return d.attempts[address]
}

func (d *stubDialer) dial(ctx context.Context, network string, address string) (net.Conn, error) {
	d.mutex.Lock()
	d.attempts[address]++
	reachable := d.reachable[address]
	d.mutex.Unlock()
	if !reachable {
		return nil, fmt.Errorf("dial %s %s: connection refused", network, address)
	}
	// A pipe is a real net.Conn the caller can close, without any listener
	local, remote := net.Pipe()
	_ = remote.Close()
	return local, nil
}

// credentialsContract declares a secret stanza, which the connection controller
// must enforce.
const credentialsContractName = "database-with-credentials"

func createCredentialsContract() {
	contract := &kubocdv1alpha1.Contract{
		ObjectMeta: metav1.ObjectMeta{Name: credentialsContractName},
		Spec: kubocdv1alpha1.ContractSpec{
			Values: &apiextensionsv1.JSON{Raw: []byte(`{
				"host": {"type": "string", "required": true},
				"port": {"type": "integer", "required": true}
			}`)},
			Secret: &apiextensionsv1.JSON{Raw: []byte(`{
				"username": {"type": "string", "required": true},
				"password": {"type": "string", "required": true}
			}`)},
		},
	}
	err := k8sClient.Create(ctx, contract)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		Expect(err).NotTo(HaveOccurred())
	}
}

func connectionCondition(name string, conditionType string) *metav1.Condition {
	connection := &kubocdv1alpha1.Connection{}
	if err := k8sClient.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, connection); err != nil {
		return nil
	}
	return meta.FindStatusCondition(connection.Status.Conditions, conditionType)
}

func conditionStatusOf(name string, conditionType string) func() metav1.ConditionStatus {
	return func() metav1.ConditionStatus {
		condition := connectionCondition(name, conditionType)
		if condition == nil {
			return metav1.ConditionUnknown
		}
		return condition.Status
	}
}

var _ = Describe("Connection validation and probing", func() {

	BeforeEach(func() {
		createTestContracts()
		createCredentialsContract()
	})

	It("should refuse a connection whose Secret does not exist, and validate it as soon as it appears", func() {
		connection := &kubocdv1alpha1.Connection{
			ObjectMeta: metav1.ObjectMeta{Name: "nocreds", Namespace: "default"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  credentialsContractName,
				Values:    &apiextensionsv1.JSON{Raw: []byte(`{"host": "nocreds.local", "port": 5432}`)},
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: "nocreds-secret"},
			},
		}
		Expect(k8sClient.Create(ctx, connection)).To(Succeed())
		defer func() { _ = k8sClient.Delete(ctx, connection) }()

		Eventually(conditionStatusOf("nocreds", kubocdv1alpha1.ConnectionConditionSecretValid), "20s", "100ms").
			Should(Equal(metav1.ConditionFalse))
		Expect(connectionCondition("nocreds", kubocdv1alpha1.ConnectionConditionSecretValid).Reason).To(Equal("SecretNotFound"))
		By("checking a connection without credentials is not consumable")
		fetched := &kubocdv1alpha1.Connection{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "nocreds", Namespace: "default"}, fetched)).To(Succeed())
		Expect(fetched.IsReady()).To(BeFalse())

		By("creating the Secret: the connection must become valid on its own")
		createSecret("default", "nocreds-secret", map[string]string{"username": "u", "password": "p"})
		Eventually(conditionStatusOf("nocreds", kubocdv1alpha1.ConnectionConditionSecretValid), "60s", "500ms").
			Should(Equal(metav1.ConditionTrue))
		deleteSecret("default", "nocreds-secret")
	})

	It("should refuse a Secret missing a key declared by the Contract", func() {
		createSecret("default", "partial-secret", map[string]string{"username": "u"})
		defer deleteSecret("default", "partial-secret")
		connection := &kubocdv1alpha1.Connection{
			ObjectMeta: metav1.ObjectMeta{Name: "partialcreds", Namespace: "default"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  credentialsContractName,
				Values:    &apiextensionsv1.JSON{Raw: []byte(`{"host": "partial.local", "port": 5432}`)},
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: "partial-secret"},
			},
		}
		Expect(k8sClient.Create(ctx, connection)).To(Succeed())
		defer func() { _ = k8sClient.Delete(ctx, connection) }()

		Eventually(conditionStatusOf("partialcreds", kubocdv1alpha1.ConnectionConditionSecretValid), "20s", "100ms").
			Should(Equal(metav1.ConditionFalse))
		condition := connectionCondition("partialcreds", kubocdv1alpha1.ConnectionConditionSecretValid)
		Expect(condition.Reason).To(Equal("MissingKeys"))
		Expect(condition.Message).To(ContainSubstring("password"))
	})

	It("should probe the endpoint, keep Reachable out of the readiness, and re-probe periodically", func() {
		createSecret("default", "probed-secret", map[string]string{"username": "u", "password": "p"})
		defer deleteSecret("default", "probed-secret")
		dialer.setReachable("probed.local:5432", true)
		connection := &kubocdv1alpha1.Connection{
			ObjectMeta: metav1.ObjectMeta{Name: "probed", Namespace: "default"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  credentialsContractName,
				Values:    &apiextensionsv1.JSON{Raw: []byte(`{"host": "probed.local", "port": 5432}`)},
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: "probed-secret"},
			},
		}
		Expect(k8sClient.Create(ctx, connection)).To(Succeed())
		defer func() { _ = k8sClient.Delete(ctx, connection) }()

		Eventually(conditionStatusOf("probed", kubocdv1alpha1.ConnectionConditionReachable), "20s", "100ms").
			Should(Equal(metav1.ConditionTrue))
		fetched := &kubocdv1alpha1.Connection{}
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "probed", Namespace: "default"}, fetched)).To(Succeed())
		Expect(fetched.Status.LastProbeTime).NotTo(BeNil(), "the probe must be timestamped")

		By("re-probing on its own, without any change on the connection")
		attempts := dialer.attemptCount("probed.local:5432")
		Eventually(func() int {
			return dialer.attemptCount("probed.local:5432")
		}, "20s", "200ms").Should(BeNumerically(">", attempts))

		By("an unreachable endpoint must NOT make the connection unconsumable")
		dialer.setReachable("probed.local:5432", false)
		Eventually(conditionStatusOf("probed", kubocdv1alpha1.ConnectionConditionReachable), "20s", "200ms").
			Should(Equal(metav1.ConditionFalse))
		Expect(k8sClient.Get(ctx, types.NamespacedName{Name: "probed", Namespace: "default"}, fetched)).To(Succeed())
		Expect(fetched.IsReady()).To(BeTrue(), "Reachable is informative, only SecretValid and Ready gate")
	})

	It("should validate a ClusterConnection against the Secret of its secretRef namespace", func() {
		createNamespace("cluster-creds")
		createSecret("cluster-creds", "corp-secret", map[string]string{"username": "u", "password": "p"})
		clusterConnection := &kubocdv1alpha1.ClusterConnection{
			ObjectMeta: metav1.ObjectMeta{Name: "corp-validated"},
			Spec: kubocdv1alpha1.ConnectionSpec{
				Contract:  credentialsContractName,
				Values:    &apiextensionsv1.JSON{Raw: []byte(`{"host": "corp.local", "port": 5432}`)},
				SecretRef: &kubocdv1alpha1.ConnectionSecretRef{Name: "corp-secret", Namespace: "cluster-creds"},
			},
		}
		Expect(k8sClient.Create(ctx, clusterConnection)).To(Succeed())
		defer func() { _ = k8sClient.Delete(ctx, clusterConnection) }()

		Eventually(func() metav1.ConditionStatus {
			fetched := &kubocdv1alpha1.ClusterConnection{}
			if err := k8sClient.Get(ctx, types.NamespacedName{Name: "corp-validated"}, fetched); err != nil {
				return metav1.ConditionUnknown
			}
			condition := meta.FindStatusCondition(fetched.Status.Conditions, kubocdv1alpha1.ConnectionConditionSecretValid)
			if condition == nil {
				return metav1.ConditionUnknown
			}
			return condition.Status
		}, "20s", "100ms").Should(Equal(metav1.ConditionTrue))
	})

	It("should leave the Ready condition of an exposed connection to the release controller", func() {
		registerTestPackage("test.local/packages/pkga", producerPackage)
		createProducerRelease("prodval")
		defer deleteRelease("prodval")
		Eventually(releasePhase("prodval"), "20s", "100ms").Should(Equal(kubocdv1alpha1.ReleasePhaseReady))

		Eventually(conditionStatusOf("prodval", kubocdv1alpha1.ConnectionConditionSecretValid), "20s", "100ms").
			Should(Equal(metav1.ConditionTrue))
		// Both writers coexist: the producer readiness on one side, the
		// credentials check on the other.
		Consistently(conditionStatusOf("prodval", kubocdv1alpha1.ConnectionConditionReady), "3s", "200ms").
			Should(Equal(metav1.ConditionTrue))
		condition := connectionCondition("prodval", kubocdv1alpha1.ConnectionConditionReady)
		Expect(condition.Reason).To(Equal(connectionReadyReason))
	})
})

func createNamespace(name string) {
	namespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	err := k8sClient.Create(ctx, namespace)
	if err != nil && !apierrors.IsAlreadyExists(err) {
		Expect(err).NotTo(HaveOccurred())
	}
}

func createSecret(namespace string, name string, data map[string]string) {
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		StringData: data,
	}
	err := k8sClient.Create(ctx, secret)
	if err == nil {
		return
	}
	Expect(apierrors.IsAlreadyExists(err)).To(BeTrue())
	existing := &corev1.Secret{}
	Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, existing)).To(Succeed())
	existing.StringData = data
	Expect(k8sClient.Update(ctx, existing)).To(Succeed())
}

func deleteSecret(namespace string, name string) {
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	err := k8sClient.Delete(ctx, secret)
	if err != nil && !apierrors.IsNotFound(err) {
		Expect(err).NotTo(HaveOccurred())
	}
}
