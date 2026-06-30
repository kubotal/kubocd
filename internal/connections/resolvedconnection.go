package connections

import (
	"fmt"
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/misc"

	"github.com/xeipuuv/gojsonschema"
	"sigs.k8s.io/yaml"
)

type ResolvedConnection interface {
}

var _ ResolvedConnection = &resolvedConnection{}

type resolvedConnection struct {
	priority int

	values map[string]interface{}
}

func newResolvedConnection(c *kv1alpha1.Connection, class *iface) (ResolvedConnection, error) {
	ret := &resolvedConnection{
		priority: c.Spec.Priority,
	}
	values := make(map[string]interface{})
	err := yaml.UnmarshalStrict(c.Spec.Values.Raw, &values)
	if err != nil {
		return nil, fmt.Errorf("unable to parse values: %w", err)
	}
	values = misc.MergeMaps(class.defaultValues, values)
	// Must check against interface schema
	validate, err := class.valuesSchema.Validate(gojsonschema.NewGoLoader(values))
	if err != nil {
		return nil, fmt.Errorf("error on values: %w", err)
	}
	if len(validate.Errors()) > 0 {
		return nil, fmt.Errorf("validation error on values: %s", validate.Errors()[0])
	}
	ret.values = values
	return ret, nil
}
