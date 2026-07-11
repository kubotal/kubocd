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

package connections

import (
	"sync"

	"k8s.io/apimachinery/pkg/types"
)

// ConsumerStore keeps track of which release consumes which connections
// (resolved or awaited), so a change on a Connection can trigger the
// re-reconciliation of its consumers. Same in-memory pattern as rolestore:
// rebuilt naturally on controller restart, as every release is reconciled.
type ConsumerStore interface {
	// SetConsumed replaces the set of connections consumed by a release
	SetConsumed(release types.NamespacedName, keys []Key)
	// UnRegister removes a (deleted) release from the store
	UnRegister(release types.NamespacedName)
	// GetConsumers returns the releases consuming a given connection
	GetConsumers(key Key) []types.NamespacedName
}

type consumerStore struct {
	mutex sync.Mutex
	// consumed connections by release (key: release.String())
	byRelease map[string][]Key
	// consuming releases by connection
	byConnection map[Key]map[string]types.NamespacedName
}

var _ ConsumerStore = &consumerStore{}

func NewConsumerStore() ConsumerStore {
	return &consumerStore{
		byRelease:    make(map[string][]Key),
		byConnection: make(map[Key]map[string]types.NamespacedName),
	}
}

func (s *consumerStore) SetConsumed(release types.NamespacedName, keys []Key) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.unregister(release)
	releaseKey := release.String()
	s.byRelease[releaseKey] = keys
	for _, key := range keys {
		consumers, ok := s.byConnection[key]
		if !ok {
			consumers = make(map[string]types.NamespacedName)
			s.byConnection[key] = consumers
		}
		consumers[releaseKey] = release
	}
}

func (s *consumerStore) UnRegister(release types.NamespacedName) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.unregister(release)
}

func (s *consumerStore) unregister(release types.NamespacedName) {
	releaseKey := release.String()
	for _, key := range s.byRelease[releaseKey] {
		delete(s.byConnection[key], releaseKey)
		if len(s.byConnection[key]) == 0 {
			delete(s.byConnection, key)
		}
	}
	delete(s.byRelease, releaseKey)
}

func (s *consumerStore) GetConsumers(key Key) []types.NamespacedName {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	consumers := make([]types.NamespacedName, 0, len(s.byConnection[key]))
	for _, release := range s.byConnection[key] {
		consumers = append(consumers, release)
	}
	return consumers
}
