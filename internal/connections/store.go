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
// (resolved or awaited) and which source Secrets it replicates, so a change on
// either can trigger the re-reconciliation of its consumers. Same in-memory
// pattern as rolestore: rebuilt naturally on controller restart, as every
// release is reconciled.
type ConsumerStore interface {
	// SetConsumed replaces the set of connections consumed by a release
	SetConsumed(release types.NamespacedName, keys []Key)
	// SetConsumedSecrets replaces the set of SOURCE secrets copied by a release
	SetConsumedSecrets(release types.NamespacedName, keys []Key)
	// UnRegister removes a (deleted) release from the store
	UnRegister(release types.NamespacedName)
	// GetConsumers returns the releases consuming a given connection
	GetConsumers(key Key) []types.NamespacedName
	// GetSecretConsumers returns the releases copying a given source secret
	GetSecretConsumers(key Key) []types.NamespacedName
}

// keyIndex is a bidirectional release <-> keys index. The reverse map is what
// the watches read; the forward one is only there to make the replacement of a
// release interest set exact (no stale entry left behind).
type keyIndex struct {
	byRelease map[string][]Key
	byKey     map[Key]map[string]types.NamespacedName
}

func newKeyIndex() *keyIndex {
	return &keyIndex{
		byRelease: make(map[string][]Key),
		byKey:     make(map[Key]map[string]types.NamespacedName),
	}
}

func (i *keyIndex) set(release types.NamespacedName, keys []Key) {
	i.remove(release)
	releaseKey := release.String()
	i.byRelease[releaseKey] = keys
	for _, key := range keys {
		consumers, ok := i.byKey[key]
		if !ok {
			consumers = make(map[string]types.NamespacedName)
			i.byKey[key] = consumers
		}
		consumers[releaseKey] = release
	}
}

func (i *keyIndex) remove(release types.NamespacedName) {
	releaseKey := release.String()
	for _, key := range i.byRelease[releaseKey] {
		delete(i.byKey[key], releaseKey)
		if len(i.byKey[key]) == 0 {
			delete(i.byKey, key)
		}
	}
	delete(i.byRelease, releaseKey)
}

func (i *keyIndex) consumers(key Key) []types.NamespacedName {
	consumers := make([]types.NamespacedName, 0, len(i.byKey[key]))
	for _, release := range i.byKey[key] {
		consumers = append(consumers, release)
	}
	return consumers
}

type consumerStore struct {
	mutex       sync.Mutex
	connections *keyIndex
	secrets     *keyIndex
}

var _ ConsumerStore = &consumerStore{}

func NewConsumerStore() ConsumerStore {
	return &consumerStore{
		connections: newKeyIndex(),
		secrets:     newKeyIndex(),
	}
}

func (s *consumerStore) SetConsumed(release types.NamespacedName, keys []Key) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.connections.set(release, keys)
}

func (s *consumerStore) SetConsumedSecrets(release types.NamespacedName, keys []Key) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.secrets.set(release, keys)
}

func (s *consumerStore) UnRegister(release types.NamespacedName) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	s.connections.remove(release)
	s.secrets.remove(release)
}

func (s *consumerStore) GetConsumers(key Key) []types.NamespacedName {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.connections.consumers(key)
}

func (s *consumerStore) GetSecretConsumers(key Key) []types.NamespacedName {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.secrets.consumers(key)
}
