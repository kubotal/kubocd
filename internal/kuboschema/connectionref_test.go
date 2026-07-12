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
	"strings"
	"testing"

	"github.com/xeipuuv/gojsonschema"
)

func validate(t *testing.T, schema map[string]interface{}, document interface{}) []gojsonschema.ResultError {
	t.Helper()
	compiled, err := gojsonschema.NewSchema(gojsonschema.NewGoLoader(schema))
	if err != nil {
		t.Fatalf("schema compilation failed: %v", err)
	}
	result, err := compiled.Validate(gojsonschema.NewGoLoader(document))
	if err != nil {
		t.Fatalf("validation failed: %v", err)
	}
	return result.Errors()
}

func parametersSchemaWithConnectionRef(t *testing.T) map[string]interface{} {
	t.Helper()
	schema, err := Kubo2openAPI(KuboSchema{
		"properties": map[string]interface{}{
			"metadataDb": map[string]interface{}{
				"type":     ConnectionRefType,
				"contract": "database-server",
				"required": true,
			},
			"replicas": map[string]interface{}{
				"type":    "integer",
				"default": 1,
			},
		},
	}, false)
	if err != nil {
		t.Fatalf("Kubo2openAPI failed: %v", err)
	}
	return schema
}

func TestConnectionRefDesugarAcceptsNameString(t *testing.T) {
	schema := parametersSchemaWithConnectionRef(t)
	errs := validate(t, schema, map[string]interface{}{"metadataDb": "cnpg-postgresql"})
	if len(errs) != 0 {
		t.Fatalf("expected no error, got %v", errs)
	}
}

func TestConnectionRefDesugarAcceptsRefObject(t *testing.T) {
	schema := parametersSchemaWithConnectionRef(t)
	errs := validate(t, schema, map[string]interface{}{
		"metadataDb": map[string]interface{}{
			"ref":       map[string]interface{}{"name": "cnpg-postgresql", "namespace": "infra"},
			"secretRef": map[string]interface{}{"name": "other-creds"},
		},
	})
	if len(errs) != 0 {
		t.Fatalf("expected no error, got %v", errs)
	}
}

func TestConnectionRefDesugarRejectsBadShapes(t *testing.T) {
	schema := parametersSchemaWithConnectionRef(t)
	for name, doc := range map[string]interface{}{
		"missing required ref": map[string]interface{}{},
		"empty name":           map[string]interface{}{"metadataDb": ""},
		"ref without name":     map[string]interface{}{"metadataDb": map[string]interface{}{"ref": map[string]interface{}{}}},
		"unknown field":        map[string]interface{}{"metadataDb": map[string]interface{}{"ref": map[string]interface{}{"name": "x"}, "foo": "bar"}},
		"number":               map[string]interface{}{"metadataDb": 42},
	} {
		if errs := validate(t, schema, doc); len(errs) == 0 {
			t.Errorf("%s: expected a validation error, got none", name)
		}
	}
}

func TestConnectionRefRequiresContract(t *testing.T) {
	_, err := Kubo2openAPI(KuboSchema{
		"properties": map[string]interface{}{
			"db": map[string]interface{}{"type": ConnectionRefType},
		},
	}, false)
	if err == nil || !strings.Contains(err.Error(), "contract") {
		t.Fatalf("expected a 'contract' error, got %v", err)
	}
}

func TestConnectionRefRejectsLiteralDefault(t *testing.T) {
	_, err := Kubo2openAPI(KuboSchema{
		"properties": map[string]interface{}{
			"db": map[string]interface{}{
				"type":     ConnectionRefType,
				"contract": "database-server",
				"default":  "cnpg-postgresql", // hardcoded literal: forbidden
			},
		},
	}, false)
	if err == nil || !strings.Contains(err.Error(), "template") {
		t.Fatalf("expected a templated-default error, got %v", err)
	}
}

func TestConnectionRefTemplatedDefaultIsKeptByDefaulter(t *testing.T) {
	schema, err := Kubo2openAPI(KuboSchema{
		"properties": map[string]interface{}{
			"oidc": map[string]interface{}{
				"type":     ConnectionRefType,
				"contract": "oidc",
				"default":  "{{ .Context.platform.connections.oidc }}",
			},
		},
	}, false)
	if err != nil {
		t.Fatalf("Kubo2openAPI failed: %v", err)
	}
	defaults, err := Defaulter(schema)
	if err != nil {
		t.Fatalf("Defaulter failed: %v", err)
	}
	if defaults["oidc"] != "{{ .Context.platform.connections.oidc }}" {
		t.Fatalf("expected templated default to be kept, got %v", defaults["oidc"])
	}
}

func TestCollectConnectionRefs(t *testing.T) {
	schema, err := Kubo2openAPI(KuboSchema{
		"properties": map[string]interface{}{
			"platform": map[string]interface{}{
				"properties": map[string]interface{}{
					"connections": map[string]interface{}{
						"properties": map[string]interface{}{
							"oidc": map[string]interface{}{
								"type":     ConnectionRefType,
								"contract": "oidc",
								"required": true,
							},
							"monitoring": map[string]interface{}{
								"type":     ConnectionRefType,
								"contract": "prometheus",
							},
						},
					},
				},
			},
			"other": map[string]interface{}{"type": "string"},
		},
	}, true)
	if err != nil {
		t.Fatalf("Kubo2openAPI failed: %v", err)
	}
	refs, err := CollectConnectionRefs(schema)
	if err != nil {
		t.Fatalf("CollectConnectionRefs failed: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("expected 2 refs, got %d: %v", len(refs), refs)
	}
	oidc, ok := refs["platform.connections.oidc"]
	if !ok || oidc.Contract != "oidc" || !oidc.Required {
		t.Fatalf("bad oidc ref: %+v", refs)
	}
	monitoring, ok := refs["platform.connections.monitoring"]
	if !ok || monitoring.Contract != "prometheus" || monitoring.Required {
		t.Fatalf("bad monitoring ref: %+v", refs)
	}
}

func TestCollectConnectionRefsRejectsArrays(t *testing.T) {
	schema, err := Kubo2openAPI(KuboSchema{
		"properties": map[string]interface{}{
			"dbs": map[string]interface{}{
				"items": map[string]interface{}{
					"type":     ConnectionRefType,
					"contract": "database-server",
				},
			},
		},
	}, false)
	if err != nil {
		t.Fatalf("Kubo2openAPI failed: %v", err)
	}
	_, err = CollectConnectionRefs(schema)
	if err == nil || !strings.Contains(err.Error(), "arrays") {
		t.Fatalf("expected an arrays error, got %v", err)
	}
}

func TestContractFieldsToSchema(t *testing.T) {
	schema, err := ContractFieldsToSchema(map[string]interface{}{
		"engine": map[string]interface{}{"type": "string", "required": true},
		"host":   map[string]interface{}{"type": "string", "required": true},
		"port":   map[string]interface{}{"type": "integer", "required": true},
	})
	if err != nil {
		t.Fatalf("ContractFieldsToSchema failed: %v", err)
	}
	good := map[string]interface{}{"engine": "postgresql", "host": "db.local", "port": 5432}
	if errs := validate(t, schema, good); len(errs) != 0 {
		t.Fatalf("expected valid values, got %v", errs)
	}
	for name, doc := range map[string]interface{}{
		"missing required": map[string]interface{}{"engine": "postgresql"},
		"bad type":         map[string]interface{}{"engine": "postgresql", "host": "db.local", "port": "5432"},
		"extra field":      map[string]interface{}{"engine": "postgresql", "host": "db.local", "port": 5432, "foo": 1},
	} {
		if errs := validate(t, schema, doc); len(errs) == 0 {
			t.Errorf("%s: expected a validation error, got none", name)
		}
	}
}

func TestContractFieldsToSchemaEmpty(t *testing.T) {
	schema, err := ContractFieldsToSchema(nil)
	if err != nil || schema != nil {
		t.Fatalf("expected nil schema without error, got %v, %v", schema, err)
	}
}

func TestContractFieldsToSchemaRejectsConnectionRef(t *testing.T) {
	_, err := ContractFieldsToSchema(map[string]interface{}{
		"db": map[string]interface{}{"type": ConnectionRefType, "contract": "database-server"},
	})
	if err == nil {
		t.Fatal("expected an error, got none")
	}
}

func TestCollectConnectionRefsRejectsForgedLiteralDefault(t *testing.T) {
	// A raw '$schema' descriptor bypasses the de-sugaring: collection is the
	// choke point that must still enforce the templated-default rule.
	schema := map[string]interface{}{
		"$schema": "http://json-schema.org/schema#",
		"type":    "object",
		"properties": map[string]interface{}{
			"db": map[string]interface{}{
				ConnectionRefMarker: map[string]interface{}{"contract": "database-server"},
				"default":           "hardcoded-connection",
			},
		},
	}
	_, err := CollectConnectionRefs(schema)
	if err == nil || !strings.Contains(err.Error(), "template") {
		t.Fatalf("expected a templated-default error, got %v", err)
	}
}

func TestCollectConnectionRefsReportsHasDefault(t *testing.T) {
	schema, err := Kubo2openAPI(KuboSchema{
		"properties": map[string]interface{}{
			"oidc": map[string]interface{}{
				"type":     ConnectionRefType,
				"contract": "oidc",
				"default":  "{{ .Context.platform.connections.oidc }}",
			},
			"db": map[string]interface{}{
				"type":     ConnectionRefType,
				"contract": "database-server",
			},
		},
	}, false)
	if err != nil {
		t.Fatalf("Kubo2openAPI failed: %v", err)
	}
	refs, err := CollectConnectionRefs(schema)
	if err != nil {
		t.Fatalf("CollectConnectionRefs failed: %v", err)
	}
	if !refs["oidc"].HasDefault || refs["db"].HasDefault {
		t.Fatalf("bad HasDefault flags: %+v", refs)
	}
}
