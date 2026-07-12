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

package kuboschema

import (
	"fmt"
	"strings"
)

// ConnectionRefType is the KuboCD schema dialect type for a reference to a
// Connection resource. Usable in package schema.parameters (the deployer picks
// the connection) and in schema.context (the platform picks it).
const ConnectionRefType = "connectionRef"

// ConnectionRefMarker is the custom JSON Schema annotation keyword left by the
// de-sugaring of a connectionRef node. JSON Schema validators ignore unknown
// keywords, and it allows retrieving connectionRef locations from an already
// de-sugared schema.
const ConnectionRefMarker = "x-kubocd-connection-ref"

// ConnectionRefInfo describes one connectionRef found in a schema.
type ConnectionRefInfo struct {
	// Path of the property, dot-joined (i.e 'platform.connections.oidc')
	Path string
	// The Contract the referenced Connection must implement
	Contract string
	// Required is true if the property is required in its enclosing object
	Required bool
	// HasDefault is true if the node carries a (templated) default.
	// Only meaningful for parameter refs: defaults are rejected on
	// schema.context refs (the name always comes from the Context).
	HasDefault bool
}

// handleConnectionRefNode de-sugars a connectionRef node into a JSON Schema
// accepting either a Connection name (string) or an object of the form
// { ref: { name, namespace? }, secretRef?: { name } }.
// The Contract name is preserved under the ConnectionRefMarker keyword.
func handleConnectionRefNode(path string, node map[string]interface{}) (map[string]interface{}, bool, error) {
	required, err := handleRequired(node)
	if err != nil {
		return nil, false, fmt.Errorf("node '%s': %w", path, err)
	}
	contract, ok := node["contract"].(string)
	if !ok || contract == "" {
		return nil, false, fmt.Errorf("node '%s': type '%s' requires a non-empty 'contract' property", path, ConnectionRefType)
	}
	result := map[string]interface{}{
		ConnectionRefMarker: map[string]interface{}{
			"contract": contract,
		},
		"oneOf": []interface{}{
			map[string]interface{}{
				"type":      "string",
				"minLength": 1,
			},
			map[string]interface{}{
				"type":                 "object",
				"additionalProperties": false,
				"required":             []string{"ref"},
				"properties": map[string]interface{}{
					"ref": map[string]interface{}{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"name"},
						"properties": map[string]interface{}{
							"name":      map[string]interface{}{"type": "string", "minLength": 1},
							"namespace": map[string]interface{}{"type": "string"},
						},
					},
					"secretRef": map[string]interface{}{
						"type":                 "object",
						"additionalProperties": false,
						"required":             []string{"name"},
						"properties": map[string]interface{}{
							"name": map[string]interface{}{"type": "string", "minLength": 1},
						},
					},
				},
			},
		},
	}
	for _, key := range []string{"title", "description"} {
		if v, ok := node[key]; ok {
			result[key] = v
		}
	}
	if def, ok := node["default"]; ok {
		// Only a template evaluated against the Context is allowed as default of a
		// connectionRef. A hardcoded literal reference would tie the package to a
		// given target, which is forbidden by design.
		defStr, ok := def.(string)
		if !ok || !strings.Contains(defStr, "{{") {
			return nil, false, fmt.Errorf("node '%s': 'default' of a %s must be a Go template string (i.e \"{{ .Context... }}\"), literal references are not allowed", path, ConnectionRefType)
		}
		result["default"] = def
	}
	return result, required, nil
}

// CollectConnectionRefs walks a de-sugared (openAPI) schema and returns the
// connectionRef declarations found, keyed by their dot-joined path.
// connectionRef is not supported inside arrays: this returns an error.
func CollectConnectionRefs(schema map[string]interface{}) (map[string]ConnectionRefInfo, error) {
	refs := make(map[string]ConnectionRefInfo)
	if len(schema) == 0 {
		return refs, nil
	}
	err := collectConnectionRefs("", schema, false, false, refs)
	if err != nil {
		return nil, err
	}
	return refs, nil
}

func collectConnectionRefs(path string, node map[string]interface{}, required bool, inArray bool, refs map[string]ConnectionRefInfo) error {
	if marker, ok := node[ConnectionRefMarker]; ok {
		if path == "" {
			// A ref at the schema ROOT has no property path to resolve into
			return fmt.Errorf("%s is not supported at the schema root", ConnectionRefType)
		}
		if inArray {
			return fmt.Errorf("node '%s': %s is not supported inside arrays", path, ConnectionRefType)
		}
		markerMap, ok := marker.(map[string]interface{})
		if !ok {
			return fmt.Errorf("node '%s': invalid %s content", path, ConnectionRefMarker)
		}
		contract, ok := markerMap["contract"].(string)
		if !ok || contract == "" {
			return fmt.Errorf("node '%s': missing 'contract' in %s", path, ConnectionRefMarker)
		}
		// Re-check the default rule here: a raw '$schema' descriptor bypasses
		// the de-sugaring (and could forge the marker), collection is the only
		// choke point every schema goes through.
		hasDefault := false
		if def, ok := node["default"]; ok {
			defStr, isStr := def.(string)
			if !isStr || !strings.Contains(defStr, "{{") {
				return fmt.Errorf("node '%s': 'default' of a %s must be a Go template string, literal references are not allowed", path, ConnectionRefType)
			}
			hasDefault = true
		}
		refs[path] = ConnectionRefInfo{
			Path:       path,
			Contract:   contract,
			Required:   required,
			HasDefault: hasDefault,
		}
		return nil
	}
	requiredChildren := requiredSet(node["required"])
	if properties, ok := node["properties"].(map[string]interface{}); ok {
		for k, v := range properties {
			child, ok := v.(map[string]interface{})
			if !ok {
				continue
			}
			childPath := k
			if path != "" {
				childPath = path + "." + k
			}
			err := collectConnectionRefs(childPath, child, requiredChildren[k], inArray, refs)
			if err != nil {
				return err
			}
		}
	}
	if items, ok := node["items"].(map[string]interface{}); ok {
		err := collectConnectionRefs(path+".[]", items, false, true, refs)
		if err != nil {
			return err
		}
	}
	return nil
}

// requiredSet normalizes a JSON Schema 'required' attribute, which may be
// a []string (built in-process) or a []interface{} (unmarshalled from YAML/JSON).
func requiredSet(required interface{}) map[string]bool {
	result := make(map[string]bool)
	switch req := required.(type) {
	case []string:
		for _, r := range req {
			result[r] = true
		}
	case []interface{}:
		for _, r := range req {
			if s, ok := r.(string); ok {
				result[s] = true
			}
		}
	}
	return result
}

// ContractFieldsToSchema de-sugars a Contract values (or secret) stanza, whose
// fields are defined directly under the node (no 'properties' wrapper), into a
// closed openAPI object schema.
func ContractFieldsToSchema(fields map[string]interface{}) (map[string]interface{}, error) {
	if len(fields) == 0 {
		// A Contract without values schema accepts anything
		return nil, nil
	}
	wrapped := map[string]interface{}{
		"type":       "object",
		"properties": fields,
	}
	schema, err := Kubo2openAPI(wrapped, false)
	if err != nil {
		return nil, err
	}
	refs, err := CollectConnectionRefs(schema)
	if err != nil {
		return nil, err
	}
	if len(refs) > 0 {
		return nil, fmt.Errorf("'%s' is not allowed in a Contract schema (connections carry final values)", ConnectionRefType)
	}
	return schema, nil
}
