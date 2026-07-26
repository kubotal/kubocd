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
	kubocdv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/cache"
	"kubocd/internal/configstore"
	"kubocd/internal/connections"
	"kubocd/internal/rolestore"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	fluxv2 "github.com/fluxcd/helm-controller/api/v2"
	"github.com/fluxcd/pkg/http/fetch"
	"github.com/fluxcd/pkg/tar"
	sourcev1 "github.com/fluxcd/source-controller/api/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	// +kubebuilder:scaffold:imports
)

// The suite runs the Release and Context controllers against envtest, with:
// - the FluxCD CRDs installed (test/crds/flux)
// - a simulator standing in for source-controller and helm-controller
//   (see fluxsim_test.go)
// - an HTTP server serving fake package artifacts (see testpackage_test.go)

var (
	ctx           context.Context
	cancel        context.CancelFunc
	testEnv       *envtest.Environment
	cfg           *rest.Config
	k8sClient     client.Client
	simulator     *fluxSimulator
	pkgServer     *httptest.Server
	artifactDir   string
	serverRoot    string
	consumerStore connections.ConsumerStore
	dialer        *stubDialer
)

func TestControllers(t *testing.T) {
	RegisterFailHandler(Fail)

	RunSpecs(t, "Controller Suite")
}

var _ = BeforeSuite(func() {
	logf.SetLogger(zap.New(zap.WriteTo(GinkgoWriter), zap.UseDevMode(true)))

	ctx, cancel = context.WithCancel(context.TODO())

	var err error
	err = kubocdv1alpha1.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())
	err = sourcev1.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())
	err = fluxv2.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())

	// +kubebuilder:scaffold:scheme

	By("bootstrapping test environment")
	testEnv = &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join("..", "..", "config", "crd", "bases"),
			filepath.Join("..", "..", "test", "crds", "flux"),
		},
		ErrorIfCRDPathMissing: true,
	}

	// Retrieve the first found binary directory to allow running tests from IDEs
	if getFirstFoundEnvTestBinaryDir() != "" {
		testEnv.BinaryAssetsDirectory = getFirstFoundEnvTestBinaryDir()
	}

	// cfg is defined in this file globally.
	cfg, err = testEnv.Start()
	Expect(err).NotTo(HaveOccurred())
	Expect(cfg).NotTo(BeNil())

	k8sClient, err = client.New(cfg, client.Options{Scheme: scheme.Scheme})
	Expect(err).NotTo(HaveOccurred())
	Expect(k8sClient).NotTo(BeNil())

	By("serving fake package artifacts")
	artifactDir, err = os.MkdirTemp("", "kubocd-test-artifacts-")
	Expect(err).NotTo(HaveOccurred())
	pkgServer = httptest.NewServer(http.FileServer(http.Dir(artifactDir)))

	serverRoot, err = os.MkdirTemp("", "kubocd-test-serverroot-")
	Expect(err).NotTo(HaveOccurred())

	By("starting the manager with the Release and Context controllers")
	k8sManager, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:         scheme.Scheme,
		Metrics:        metricsserver.Options{BindAddress: "0"},
		LeaderElection: false,
	})
	Expect(err).NotTo(HaveOccurred())

	testLogger := ctrl.Log.WithName("test")

	theConfigStore := configstore.New()
	err = theConfigStore.Init(ctx, k8sClient, "default")
	Expect(err).NotTo(HaveOccurred())
	roleStore := rolestore.New(theConfigStore, testLogger.WithName("roleStore"))
	consumerStore = connections.NewConsumerStore()

	archiveFetcher := fetch.New(fetch.WithRetries(2), fetch.WithMaxDownloadSize(tar.UnlimitedUntarSize),
		fetch.WithUntar(tar.WithMaxUntarSize(tar.UnlimitedUntarSize)))

	releaseReconciler := &ReleaseReconciler{
		Client:          k8sManager.GetClient(),
		EventRecorder:   k8sManager.GetEventRecorderFor("release"),
		Logger:          testLogger.WithName("ReleaseReconciler"),
		Fetcher:         archiveFetcher,
		ServerRoot:      serverRoot,
		HelmRepoAdvAddr: "localhost:9090",
		PackageCache:    cache.NewCache(time.Second*60, testLogger.WithName("PackageCache")),
		ConfigStore:     theConfigStore,
		RoleStore:       roleStore,
		ConsumerStore:   consumerStore,
	}

	findConsumers := EnqueueConsumersOfConnection(consumerStore, testLogger.WithName("connectionWatch"))
	findSecretConsumers := EnqueueConsumersOfSecret(consumerStore, testLogger.WithName("connectionSecretWatch"))

	// Same wiring as the controller command: the pruning of the connection
	// secret copies reads this index.
	Expect(IndexConnectionSecretConsumers(ctx, k8sManager.GetFieldIndexer())).To(Succeed())

	// Same wiring as the controller command: reconcile-all on Contract events
	findAllReleases := func(watchCtx context.Context, obj client.Object) []reconcile.Request {
		releases := kubocdv1alpha1.ReleaseList{}
		if err := k8sManager.GetClient().List(watchCtx, &releases); err != nil {
			return nil
		}
		requests := make([]reconcile.Request, 0, len(releases.Items))
		for _, item := range releases.Items {
			requests = append(requests, reconcile.Request{NamespacedName: types.NamespacedName{
				Name: item.GetName(), Namespace: item.GetNamespace(),
			}})
		}
		return requests
	}

	err = ctrl.NewControllerManagedBy(k8sManager).
		For(&kubocdv1alpha1.Release{}).
		Named("kubocd-release").
		Owns(&sourcev1.OCIRepository{}).
		Owns(&sourcev1.HelmRepository{}).
		Owns(&fluxv2.HelmRelease{}).
		Owns(&kubocdv1alpha1.Connection{}, builder.WithPredicates(ConnectionChangePredicate())).
		Watches(&kubocdv1alpha1.Connection{}, handler.EnqueueRequestsFromMapFunc(findConsumers), builder.WithPredicates(ConnectionChangePredicate())).
		Watches(&kubocdv1alpha1.ClusterConnection{}, handler.EnqueueRequestsFromMapFunc(findConsumers), builder.WithPredicates(ConnectionChangePredicate())).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(findSecretConsumers), builder.WithPredicates(ConnectionSecretPredicate())).
		Watches(&kubocdv1alpha1.Contract{}, handler.EnqueueRequestsFromMapFunc(findAllReleases)).
		Complete(releaseReconciler)
	Expect(err).NotTo(HaveOccurred())

	// Same wiring as the controller command: one reconciler for both connection
	// kinds. The probe period is shortened, some specs wait for a re-probe.
	dialer = newStubDialer()
	connectionReconciler := &ConnectionReconciler{
		Client:        k8sManager.GetClient(),
		EventRecorder: k8sManager.GetEventRecorderFor("connection"),
		Logger:        testLogger.WithName("ConnectionReconciler"),
		ProbeTimeout:  time.Second,
		ProbeInterval: 2 * time.Second,
		DialContext:   dialer.dial,
	}
	err = ctrl.NewControllerManagedBy(k8sManager).
		For(&kubocdv1alpha1.Connection{}, builder.WithPredicates(ConnectionSpecPredicate())).
		Named("kubocd-connection").
		Complete(connectionReconciler)
	Expect(err).NotTo(HaveOccurred())
	err = ctrl.NewControllerManagedBy(k8sManager).
		For(&kubocdv1alpha1.ClusterConnection{}, builder.WithPredicates(ConnectionSpecPredicate())).
		Named("kubocd-clusterconnection").
		Complete(connectionReconciler)
	Expect(err).NotTo(HaveOccurred())

	contextReconciler := &ContextReconciler{
		Client:        k8sManager.GetClient(),
		EventRecorder: k8sManager.GetEventRecorderFor("context"),
		Logger:        testLogger.WithName("ContextReconciler"),
	}
	err = ctrl.NewControllerManagedBy(k8sManager).
		For(&kubocdv1alpha1.Context{}).
		Named("kubocd-context").
		Complete(contextReconciler)
	Expect(err).NotTo(HaveOccurred())

	go func() {
		defer GinkgoRecover()
		err = k8sManager.Start(ctx)
		Expect(err).NotTo(HaveOccurred())
	}()

	By("starting the flux simulator")
	simulator = newFluxSimulator(k8sClient)
	simulator.start(ctx)
})

var _ = AfterSuite(func() {
	By("tearing down the test environment")
	cancel()
	if pkgServer != nil {
		pkgServer.Close()
	}
	if artifactDir != "" {
		_ = os.RemoveAll(artifactDir)
	}
	if serverRoot != "" {
		_ = os.RemoveAll(serverRoot)
	}
	err := testEnv.Stop()
	Expect(err).NotTo(HaveOccurred())
})

// getFirstFoundEnvTestBinaryDir locates the first binary in the specified path.
// ENVTEST-based tests depend on specific binaries, usually located in paths set by
// controller-runtime. When running tests directly (e.g., via an IDE) without using
// Makefile targets, the 'BinaryAssetsDirectory' must be explicitly configured.
//
// This function streamlines the process by finding the required binaries, similar to
// setting the 'KUBEBUILDER_ASSETS' environment variable. To ensure the binaries are
// properly set up, run 'make setup-envtest' beforehand.
func getFirstFoundEnvTestBinaryDir() string {
	basePath := filepath.Join("..", "..", "bin", "k8s")
	entries, err := os.ReadDir(basePath)
	if err != nil {
		logf.Log.Error(err, "Failed to read directory", "path", basePath)
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return filepath.Join(basePath, entry.Name())
		}
	}
	return ""
}
