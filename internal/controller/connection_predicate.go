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

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

// ConnectionChangePredicate filters Connection/ClusterConnection events down
// to what matters: creations and deletions always pass, updates only when the
// spec (generation) or the Ready condition changed. Without it, every status
// write (i.e the producer refreshing a message) fans out a full reconcile of
// every consumer.
func ConnectionChangePredicate() predicate.Predicate {
	return predicate.Funcs{
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectOld == nil || e.ObjectNew == nil {
				return true
			}
			if e.ObjectOld.GetGeneration() != e.ObjectNew.GetGeneration() {
				return true
			}
			return readyStatusOf(e.ObjectOld) != readyStatusOf(e.ObjectNew)
		},
	}
}

func readyStatusOf(obj client.Object) metav1.ConditionStatus {
	var conditions []metav1.Condition
	switch connection := obj.(type) {
	case *kv1alpha1.Connection:
		conditions = connection.Status.Conditions
	case *kv1alpha1.ClusterConnection:
		conditions = connection.Status.Conditions
	default:
		return metav1.ConditionUnknown
	}
	condition := meta.FindStatusCondition(conditions, kv1alpha1.ConnectionConditionReady)
	if condition == nil {
		// No Ready condition at all: autonomous semantics (ready)
		return metav1.ConditionTrue
	}
	return condition.Status
}
