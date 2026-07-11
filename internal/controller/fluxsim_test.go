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
	"sync"
	"time"

	fluxv2 "github.com/fluxcd/helm-controller/api/v2"
	fluxmeta "github.com/fluxcd/pkg/apis/meta"
	sourcev1 "github.com/fluxcd/source-controller/api/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// fluxSimulator stands in for source-controller and helm-controller in envtest:
//   - OCIRepositories referencing a registered artifact become Ready, with
//     status.artifact pointing to the fake package server
//   - HelmRepositories become Ready
//   - HelmReleases become Ready, unless explicitly held (to simulate a producer
//     release which is not READY yet)
type fluxSimulator struct {
	mutex     sync.Mutex
	client    client.Client
	artifacts map[string]*simulatedArtifact // key: "<spec.url>:<tag>"
	holdHelm  map[string]bool               // key: "<namespace>/<name>"
}

type simulatedArtifact struct {
	url      string
	digest   string
	revision string
}

func newFluxSimulator(c client.Client) *fluxSimulator {
	return &fluxSimulator{
		client:    c,
		artifacts: make(map[string]*simulatedArtifact),
		holdHelm:  make(map[string]bool),
	}
}

func (s *fluxSimulator) registerArtifact(ociURL, tag string, artifact *simulatedArtifact) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.artifacts[fmt.Sprintf("%s:%s", ociURL, tag)] = artifact
}

// setHelmHold controls whether the given HelmRelease is kept NOT ready.
// Used to simulate a not-yet-READY (or no-longer-READY) producer release.
func (s *fluxSimulator) setHelmHold(namespace, name string, hold bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.holdHelm[fmt.Sprintf("%s/%s", namespace, name)] = hold
}

func (s *fluxSimulator) start(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(50 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.tick(ctx)
			}
		}
	}()
}

func (s *fluxSimulator) tick(ctx context.Context) {
	s.tickOciRepositories(ctx)
	s.tickHelmRepositories(ctx)
	s.tickHelmReleases(ctx)
}

func (s *fluxSimulator) tickOciRepositories(ctx context.Context) {
	list := &sourcev1.OCIRepositoryList{}
	if err := s.client.List(ctx, list); err != nil {
		return
	}
	for i := range list.Items {
		repo := &list.Items[i]
		if repo.Spec.Reference == nil {
			continue
		}
		s.mutex.Lock()
		artifact := s.artifacts[fmt.Sprintf("%s:%s", repo.Spec.URL, repo.Spec.Reference.Tag)]
		s.mutex.Unlock()
		if artifact == nil {
			continue
		}
		ready := meta.FindStatusCondition(repo.Status.Conditions, "Ready")
		if repo.Status.Artifact != nil && repo.Status.Artifact.Revision == artifact.revision &&
			ready != nil && ready.Status == metav1.ConditionTrue {
			continue
		}
		repo.Status.Artifact = &fluxmeta.Artifact{
			Path:           "package.tar.gz",
			URL:            artifact.url,
			Revision:       artifact.revision,
			Digest:         artifact.digest,
			LastUpdateTime: metav1.Now(),
		}
		repo.Status.ObservedGeneration = repo.Generation
		meta.SetStatusCondition(&repo.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionTrue,
			Reason:             "Succeeded",
			Message:            "simulated artifact available",
			ObservedGeneration: repo.Generation,
		})
		_ = s.client.Status().Update(ctx, repo)
	}
}

func (s *fluxSimulator) tickHelmRepositories(ctx context.Context) {
	list := &sourcev1.HelmRepositoryList{}
	if err := s.client.List(ctx, list); err != nil {
		return
	}
	for i := range list.Items {
		repo := &list.Items[i]
		ready := meta.FindStatusCondition(repo.Status.Conditions, "Ready")
		if ready != nil && ready.Status == metav1.ConditionTrue && repo.Status.Artifact != nil {
			continue
		}
		repo.Status.ObservedGeneration = repo.Generation
		// The controller requires a non-nil artifact. Its content is never
		// fetched in tests (helm-controller is simulated too).
		repo.Status.Artifact = &fluxmeta.Artifact{
			Path:           "index.yaml",
			URL:            fmt.Sprintf("%s/index.yaml", repo.Spec.URL),
			Revision:       "test",
			Digest:         "sha256:0000000000000000000000000000000000000000000000000000000000000000",
			LastUpdateTime: metav1.Now(),
		}
		meta.SetStatusCondition(&repo.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionTrue,
			Reason:             "Succeeded",
			Message:            "simulated helm repository ready",
			ObservedGeneration: repo.Generation,
		})
		_ = s.client.Status().Update(ctx, repo)
	}
}

func (s *fluxSimulator) tickHelmReleases(ctx context.Context) {
	list := &fluxv2.HelmReleaseList{}
	if err := s.client.List(ctx, list); err != nil {
		return
	}
	for i := range list.Items {
		helmRelease := &list.Items[i]
		s.mutex.Lock()
		hold := s.holdHelm[fmt.Sprintf("%s/%s", helmRelease.Namespace, helmRelease.Name)]
		s.mutex.Unlock()
		wantStatus := metav1.ConditionTrue
		wantReason := "TestReady"
		if hold {
			wantStatus = metav1.ConditionFalse
			wantReason = "TestHold"
		}
		ready := meta.FindStatusCondition(helmRelease.Status.Conditions, "Ready")
		if ready != nil && ready.Status == wantStatus {
			continue
		}
		helmRelease.Status.ObservedGeneration = helmRelease.Generation
		meta.SetStatusCondition(&helmRelease.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             wantStatus,
			Reason:             wantReason,
			Message:            "simulated helm release state",
			ObservedGeneration: helmRelease.Generation,
		})
		_ = s.client.Status().Update(ctx, helmRelease)
	}
}
