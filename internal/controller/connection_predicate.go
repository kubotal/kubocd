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
	"bytes"
	kv1alpha1 "kubocd/api/v1alpha1"
	"maps"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

// ConnectionChangePredicate filters Connection/ClusterConnection events down
// to what matters: creations and deletions always pass, updates only when the
// spec (generation) or the effective readiness changed. Without it, every
// status write (i.e the connection controller stamping its last probe time)
// fans out a full reconcile of every consumer.
func ConnectionChangePredicate() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectOld == nil || e.ObjectNew == nil {
				return true
			}
			if e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() {
				return true
			}
			return readinessOf(e.ObjectOld) != readinessOf(e.ObjectNew)
		},
	}
}

// ConnectionSpecPredicate filters the events feeding the Connection controller
// down to spec changes (creations and deletions still pass). The controller
// stamps the time of its last probe in the status at every pass: without this
// filter its own writes would come back to it as new events, and the probe
// would spin instead of running on its requeue period.
func ConnectionSpecPredicate() predicate.Predicate {
	return predicate.GenerationChangedPredicate{}
}

// ConnectionSecretPredicate keeps only the Secret events which can change a
// propagated copy: a content change. The controller watches the Secrets of the
// whole cluster, so letting a metadata-only update through would re-reconcile
// consumer releases for nothing.
func ConnectionSecretPredicate() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldSecret, okOld := e.ObjectOld.(*corev1.Secret)
			newSecret, okNew := e.ObjectNew.(*corev1.Secret)
			if !okOld || !okNew {
				return true
			}
			return !maps.EqualFunc(oldSecret.Data, newSecret.Data, bytes.Equal)
		},
	}
}

func readinessOf(obj client.Object) bool {
	switch connection := obj.(type) {
	case *kv1alpha1.Connection:
		return kv1alpha1.ConnectionReady(connection.Status.Conditions)
	case *kv1alpha1.ClusterConnection:
		return kv1alpha1.ConnectionReady(connection.Status.Conditions)
	default:
		return false
	}
}
