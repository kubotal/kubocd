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
	"bytes"
	"fmt"
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/kuboschema"
	"math"
	"sync"

	"github.com/xeipuuv/gojsonschema"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

// JsonToMap decodes an apiextensions JSON blob into a map. A nil blob decodes
// to an empty map. Integral numbers are normalized to int64: the default
// float64 decoding would render large integers in scientific notation inside
// templates (i.e a port or a quota of 10000000 becoming "1e+07").
func JsonToMap(blob *apiextensionsv1.JSON) (map[string]interface{}, error) {
	result := make(map[string]interface{})
	if blob == nil || len(blob.Raw) == 0 {
		return result, nil
	}
	err := yaml.Unmarshal(blob.Raw, &result)
	if err != nil {
		return nil, err
	}
	normalizeNumbers(result)
	return result, nil
}

// normalizeNumbers converts integral float64 values (within the exact float64
// integer range) to int64, in place, recursively.
func normalizeNumbers(m map[string]interface{}) {
	for k, v := range m {
		m[k] = normalizeNumber(v)
	}
}

func normalizeNumber(v interface{}) interface{} {
	switch value := v.(type) {
	case float64:
		if value == math.Trunc(value) && math.Abs(value) < (1<<53) {
			return int64(value)
		}
		return value
	case map[string]interface{}:
		normalizeNumbers(value)
		return value
	case []interface{}:
		for i := range value {
			value[i] = normalizeNumber(value[i])
		}
		return value
	default:
		return v
	}
}

// compiledSchemaCache caches the de-sugared and compiled values schema of
// Contracts, keyed by name: the schema was otherwise recompiled on every
// resolution, every expose apply and every admission. Invalidation compares
// the RAW schema bytes (not the resourceVersion): correct whatever the
// object lifecycle (recreation, distinct clients in tests...).
var compiledSchemaCache sync.Map // map[string]compiledContractSchema

type compiledContractSchema struct {
	raw    []byte
	schema *gojsonschema.Schema // nil = contract accepts anything
}

func compiledValuesSchema(contract *kv1alpha1.Contract) (*gojsonschema.Schema, error) {
	var raw []byte
	if contract.Spec.Values != nil {
		raw = contract.Spec.Values.Raw
	}
	if cached, ok := compiledSchemaCache.Load(contract.Name); ok {
		entry := cached.(compiledContractSchema)
		if bytes.Equal(entry.raw, raw) {
			return entry.schema, nil
		}
	}
	fields, err := JsonToMap(contract.Spec.Values)
	if err != nil {
		return nil, fmt.Errorf("contract '%s': invalid values schema: %w", contract.Name, err)
	}
	schema, err := kuboschema.ContractFieldsToSchema(fields)
	if err != nil {
		return nil, fmt.Errorf("contract '%s': invalid values schema: %w", contract.Name, err)
	}
	var compiled *gojsonschema.Schema
	if schema != nil {
		compiled, err = gojsonschema.NewSchema(gojsonschema.NewGoLoader(schema))
		if err != nil {
			return nil, fmt.Errorf("contract '%s': invalid values schema: %w", contract.Name, err)
		}
	}
	compiledSchemaCache.Store(contract.Name, compiledContractSchema{
		raw:    append([]byte(nil), raw...),
		schema: compiled,
	})
	return compiled, nil
}

// ValidateAgainstContract validates connection values against the values schema
// of a Contract. A Contract without values schema accepts anything.
func ValidateAgainstContract(contract *kv1alpha1.Contract, values *apiextensionsv1.JSON) error {
	compiled, err := compiledValuesSchema(contract)
	if err != nil {
		return err
	}
	if compiled == nil {
		return nil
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
