package connections

import (
	"fmt"
	"kubocd/internal/kuboschema"

	kv1alpha1 "kubocd/api/v1alpha1"

	"github.com/xeipuuv/gojsonschema"
	"sigs.k8s.io/yaml"
)

//type ConnectionClass interface {
//	GetGeneration() int64
//	GetDefaultValue() map[string]interface{}
//	GetValuesSchema()  *gojsonschema.Schema
//}
//
//var _ ConnectionClass = &connectionClass{}

type connectionClass struct {

	// metadata.generation
	generation int64

	// If false, error in case of multiple providers on a binding
	allowMultiple bool

	// Default values, deduced from the schema
	defaultValues map[string]interface{}

	// The schema itself, in its compiled form
	valuesSchema *gojsonschema.Schema
}

func newConnectionClass(obj *kv1alpha1.ConnectionClass) (*connectionClass, error) {

	ret := &connectionClass{
		allowMultiple: obj.Spec.AllowMultiple,
		generation:    obj.Generation,
	}
	// Convert k8s form to KuboSchema
	sch := make(kuboschema.KuboSchema)
	err := yaml.UnmarshalStrict(obj.Spec.Schema.Raw, &sch)
	if err != nil {
		return nil, fmt.Errorf("unable to parse schema: %w", err)
	}

	// Translate potential KubocdSchema to JSON/openAPI format
	sch, err = kuboschema.Kubo2openAPI(sch, false)
	if err != nil {
		return nil, fmt.Errorf("error on kubocd schema conversion: %w", err)
	}
	// Setup default value
	ret.defaultValues, err = kuboschema.Defaulter(sch)
	if err != nil {
		return nil, fmt.Errorf("error on default values setting: %w", err)

	}
	// And compile the schema
	ret.valuesSchema, err = gojsonschema.NewSchema(gojsonschema.NewGoLoader(sch))
	if err != nil {
		return nil, fmt.Errorf("error on schema compilation: %w", err)
	}
	return ret, nil
}

//func (c *connectionClass) GetGeneration() int64 {
//	return c.generation
//}
