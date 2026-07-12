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

package v1alpha1

import (
	"context"
	"fmt"
	kubocdv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/connections"
	"kubocd/internal/kuboschema"

	"github.com/go-logr/logr"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// SetupContractWebhookWithManager registers the webhook for Contract in the manager.
func SetupContractWebhookWithManager(mgr ctrl.Manager) error {
	return ctrl.NewWebhookManagedBy(mgr, &kubocdv1alpha1.Contract{}).
		WithValidator(&ContractCustomValidator{
			logger: mgr.GetLogger().WithName("contract-webhook-validator"),
		}).
		Complete()
}

// validateContractSpec checks that both schema stanzas of a Contract (values
// AND secret) de-sugar to valid schemas. Without this, an invalid Contract is
// only discovered at first use, and spec.secret was never parsed at all.
func validateContractSpec(name string, spec *kubocdv1alpha1.ContractSpec) error {
	for stanza, blob := range map[string]*apiextensionsv1.JSON{"values": spec.Values, "secret": spec.Secret} {
		fields, err := connections.JsonToMap(blob)
		if err != nil {
			return fmt.Errorf("contract '%s': invalid %s: %w", name, stanza, err)
		}
		_, err = kuboschema.ContractFieldsToSchema(fields)
		if err != nil {
			return fmt.Errorf("contract '%s': invalid %s schema: %w", name, stanza, err)
		}
	}
	return nil
}

// +kubebuilder:webhook:path=/validate-kubocd-kubotal-io-v1alpha1-contract,mutating=false,failurePolicy=fail,sideEffects=None,groups=kubocd.kubotal.io,resources=contracts,verbs=create;update,versions=v1alpha1,name=vcontract-v1alpha1.kb.io,admissionReviewVersions=v1

// ContractCustomValidator struct is responsible for validating the Contract
// resource when it is created or updated.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
type ContractCustomValidator struct {
	logger logr.Logger
}

var _ admission.Validator[*kubocdv1alpha1.Contract] = &ContractCustomValidator{}

// ValidateCreate implements admission.Validator so a webhook will be registered for the type Contract.
func (v *ContractCustomValidator) ValidateCreate(ctx context.Context, contract *kubocdv1alpha1.Contract) (admission.Warnings, error) {
	v.logger.Info("Validation for Contract upon creation", "name", contract.GetName())
	return nil, validateContractSpec(contract.GetName(), &contract.Spec)
}

// ValidateUpdate implements admission.Validator so a webhook will be registered for the type Contract.
func (v *ContractCustomValidator) ValidateUpdate(ctx context.Context, oldObj, contract *kubocdv1alpha1.Contract) (admission.Warnings, error) {
	v.logger.Info("Validation for Contract upon update", "name", contract.GetName())
	return nil, validateContractSpec(contract.GetName(), &contract.Spec)
}

// ValidateDelete implements admission.Validator so a webhook will be registered for the type Contract.
func (v *ContractCustomValidator) ValidateDelete(ctx context.Context, contract *kubocdv1alpha1.Contract) (admission.Warnings, error) {
	return nil, nil
}
