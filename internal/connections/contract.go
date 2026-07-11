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
	"fmt"
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/kuboschema"

	"github.com/xeipuuv/gojsonschema"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

// JsonToMap decodes an apiextensions JSON blob into a map. A nil blob decodes
// to an empty map.
func JsonToMap(blob *apiextensionsv1.JSON) (map[string]interface{}, error) {
	result := make(map[string]interface{})
	if blob == nil || len(blob.Raw) == 0 {
		return result, nil
	}
	err := yaml.Unmarshal(blob.Raw, &result)
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ValidateAgainstContract validates connection values against the values schema
// of a Contract. A Contract without values schema accepts anything.
func ValidateAgainstContract(contract *kv1alpha1.Contract, values *apiextensionsv1.JSON) error {
	fields, err := JsonToMap(contract.Spec.Values)
	if err != nil {
		return fmt.Errorf("contract '%s': invalid values schema: %w", contract.Name, err)
	}
	schema, err := kuboschema.ContractFieldsToSchema(fields)
	if err != nil {
		return fmt.Errorf("contract '%s': invalid values schema: %w", contract.Name, err)
	}
	if schema == nil {
		return nil
	}
	compiled, err := gojsonschema.NewSchema(gojsonschema.NewGoLoader(schema))
	if err != nil {
		return fmt.Errorf("contract '%s': invalid values schema: %w", contract.Name, err)
	}
	valuesMap, err := JsonToMap(values)
	if err != nil {
		return fmt.Errorf("invalid values: %w", err)
	}
	result, err := compiled.Validate(gojsonschema.NewGoLoader(valuesMap))
	if err != nil {
		return fmt.Errorf("values validation against contract '%s' failed: %w", contract.Name, err)
	}
	if len(result.Errors()) > 0 {
		return fmt.Errorf("values do not conform to contract '%s': %s", contract.Name, result.Errors()[0])
	}
	return nil
}
