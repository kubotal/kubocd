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
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func condition(conditionType string, status metav1.ConditionStatus) metav1.Condition {
	return metav1.Condition{
		Type:               conditionType,
		Status:             status,
		Reason:             "Test",
		LastTransitionTime: metav1.Now(),
	}
}

// The status is handed out by the cached client, which relies on DeepCopy to
// protect the shared informer cache. A pointer field left out of the generated
// deepcopy is aliased instead of copied, and a controller stamping its probe
// time would then be writing into the cache of every other one.
func TestConnectionStatusDeepCopyDetachesProbeTime(t *testing.T) {
	original := &ConnectionStatus{
		LastProbeTime: &metav1.Time{Time: time.Unix(1000, 0)},
	}
	copied := original.DeepCopy()
	if copied.LastProbeTime == original.LastProbeTime {
		t.Fatal("LastProbeTime is shared with the original instead of being copied")
	}
	if !copied.LastProbeTime.Equal(original.LastProbeTime) {
		t.Errorf("LastProbeTime = %v, expected %v", copied.LastProbeTime, original.LastProbeTime)
	}
}

func TestConnectionReady(t *testing.T) {
	tests := []struct {
		name       string
		conditions []metav1.Condition
		expected   bool
	}{
		{
			name:       "an autonomous connection carries no condition at all",
			conditions: nil,
			expected:   true,
		},
		{
			// The whole point of the AND: writing a non-gating condition on the
			// connections of a live platform must not put every one of them, and
			// therefore every consumer release, on hold.
			name:       "a non-gating condition alone does not block",
			conditions: []metav1.Condition{condition(ConnectionConditionReachable, metav1.ConditionTrue)},
			expected:   true,
		},
		{
			name:       "an unreachable service is not a reason to stop consuming",
			conditions: []metav1.Condition{condition(ConnectionConditionReachable, metav1.ConditionFalse)},
			expected:   true,
		},
		{
			name:       "a not-ready producer blocks",
			conditions: []metav1.Condition{condition(ConnectionConditionReady, metav1.ConditionFalse)},
			expected:   false,
		},
		{
			name:       "absent credentials block",
			conditions: []metav1.Condition{condition(ConnectionConditionSecretValid, metav1.ConditionFalse)},
			expected:   false,
		},
		{
			name: "every gating condition must hold",
			conditions: []metav1.Condition{
				condition(ConnectionConditionReady, metav1.ConditionTrue),
				condition(ConnectionConditionSecretValid, metav1.ConditionFalse),
				condition(ConnectionConditionReachable, metav1.ConditionTrue),
			},
			expected: false,
		},
		{
			name: "a fully checked connection is consumable",
			conditions: []metav1.Condition{
				condition(ConnectionConditionReady, metav1.ConditionTrue),
				condition(ConnectionConditionSecretValid, metav1.ConditionTrue),
				condition(ConnectionConditionReachable, metav1.ConditionFalse),
			},
			expected: true,
		},
		{
			name:       "an unknown gating status blocks",
			conditions: []metav1.Condition{condition(ConnectionConditionReady, metav1.ConditionUnknown)},
			expected:   false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := ConnectionReady(test.conditions); got != test.expected {
				t.Errorf("ConnectionReady(%v) = %v, expected %v", test.conditions, got, test.expected)
			}
		})
	}
}
