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
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func TestJsonToMapNormalizesIntegralNumbers(t *testing.T) {
	m, err := JsonToMap(&apiextensionsv1.JSON{Raw: []byte(`{
		"port": 5432,
		"quota": 10000000,
		"ratio": 1.5,
		"nested": {"maxSize": 1073741824, "items": [8080, 2.25]}
	}`)})
	if err != nil {
		t.Fatalf("JsonToMap failed: %v", err)
	}
	if v, ok := m["port"].(int64); !ok || v != 5432 {
		t.Errorf("port should be int64(5432), got %T %v", m["port"], m["port"])
	}
	// The motivating case: %v on float64(1e7) renders "1e+07" in templates
	if v, ok := m["quota"].(int64); !ok || v != 10000000 {
		t.Errorf("quota should be int64, got %T %v", m["quota"], m["quota"])
	}
	if v, ok := m["ratio"].(float64); !ok || v != 1.5 {
		t.Errorf("ratio should stay float64, got %T %v", m["ratio"], m["ratio"])
	}
	nested := m["nested"].(map[string]interface{})
	if _, ok := nested["maxSize"].(int64); !ok {
		t.Errorf("nested integral should be int64, got %T", nested["maxSize"])
	}
	items := nested["items"].([]interface{})
	if _, ok := items[0].(int64); !ok {
		t.Errorf("integral in slice should be int64, got %T", items[0])
	}
	if _, ok := items[1].(float64); !ok {
		t.Errorf("non-integral in slice should stay float64, got %T", items[1])
	}
}
