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

package misc

import "strings"

// GetPath returns the value at a dot-joined path in a nested map.
// The second return value is false if any segment is missing or not a map.
func GetPath(m map[string]interface{}, path string) (interface{}, bool) {
	segments := strings.Split(path, ".")
	var current interface{} = m
	for _, segment := range segments {
		currentMap, ok := current.(map[string]interface{})
		if !ok {
			return nil, false
		}
		current, ok = currentMap[segment]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

// SetPath sets the value at a dot-joined path in a nested map, creating
// intermediate maps as needed. Returns false if an intermediate segment
// exists but is not a map.
func SetPath(m map[string]interface{}, path string, value interface{}) bool {
	segments := strings.Split(path, ".")
	current := m
	for _, segment := range segments[:len(segments)-1] {
		next, ok := current[segment]
		if !ok {
			nextMap := make(map[string]interface{})
			current[segment] = nextMap
			current = nextMap
			continue
		}
		nextMap, ok := next.(map[string]interface{})
		if !ok {
			return false
		}
		current = nextMap
	}
	current[segments[len(segments)-1]] = value
	return true
}

// DeletePath removes the value at a dot-joined path in a nested map, if present.
func DeletePath(m map[string]interface{}, path string) {
	segments := strings.Split(path, ".")
	current := m
	for _, segment := range segments[:len(segments)-1] {
		next, ok := current[segment].(map[string]interface{})
		if !ok {
			return
		}
		current = next
	}
	delete(current, segments[len(segments)-1])
}
