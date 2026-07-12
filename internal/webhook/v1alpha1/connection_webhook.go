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

	"github.com/go-logr/logr"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

// SetupConnectionWebhookWithManager registers the webhooks for Connection and
// ClusterConnection in the manager.
func SetupConnectionWebhookWithManager(mgr ctrl.Manager) error {
	// APIReader (no cache): a Contract created milliseconds before its first
	// Connection must be visible, and admission volume is low.
	err := ctrl.NewWebhookManagedBy(mgr, &kubocdv1alpha1.Connection{}).
		WithValidator(&ConnectionCustomValidator{
			reader: mgr.GetAPIReader(),
			logger: mgr.GetLogger().WithName("connection-webhook-validator"),
		}).
		Complete()
	if err != nil {
		return err
	}
	return ctrl.NewWebhookManagedBy(mgr, &kubocdv1alpha1.ClusterConnection{}).
		WithValidator(&ClusterConnectionCustomValidator{
			reader: mgr.GetAPIReader(),
			logger: mgr.GetLogger().WithName("clusterconnection-webhook-validator"),
		}).
		Complete()
}

// validateConnectionSpec checks a Connection (or ClusterConnection) spec against
// its Contract, at admission. This covers autonomous Connections, written by
// hand: the ones created by the controller from an 'exposes' stanza have
// already been validated at rendering time (and pass here as well).
func validateConnectionSpec(ctx context.Context, c client.Reader, name string, spec *kubocdv1alpha1.ConnectionSpec, clusterScoped bool) error {
	// spec.values must be a JSON object, even when the Contract carries no
	// values schema (ValidateAgainstContract would then skip decoding).
	if _, err := connections.JsonToMap(spec.Values); err != nil {
		return fmt.Errorf("connection '%s': values must be an object: %w", name, err)
	}
	// secretRef.namespace: only a ClusterConnection needs (and may carry) it,
	// a namespaced Connection secret always lives in the Connection namespace.
	if spec.SecretRef != nil {
		if clusterScoped && spec.SecretRef.Namespace == "" {
			return fmt.Errorf("clusterconnection '%s': secretRef.namespace is required (a cluster-scoped connection has no namespace to resolve the Secret in)", name)
		}
		if !clusterScoped && spec.SecretRef.Namespace != "" {
			return fmt.Errorf("connection '%s': secretRef.namespace is not allowed (the Secret always lives in the Connection namespace)", name)
		}
	}
	contract := &kubocdv1alpha1.Contract{}
	err := c.Get(ctx, types.NamespacedName{Name: spec.Contract}, contract)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("connection '%s': contract '%s' not found", name, spec.Contract)
		}
		return fmt.Errorf("connection '%s': unable to fetch contract '%s': %w", name, spec.Contract, err)
	}
	err = connections.ValidateAgainstContract(contract, spec.Values)
	if err != nil {
		return fmt.Errorf("connection '%s': %w", name, err)
	}
	return nil
}

// NOTE: The 'path' attribute must follow a specific pattern and should not be modified directly here.
// Modifying the path for an invalid path can cause API server errors; failing to locate the webhook.
// +kubebuilder:webhook:path=/validate-kubocd-kubotal-io-v1alpha1-connection,mutating=false,failurePolicy=fail,sideEffects=None,groups=kubocd.kubotal.io,resources=connections,verbs=create;update,versions=v1alpha1,name=vconnection-v1alpha1.kb.io,admissionReviewVersions=v1

// ConnectionCustomValidator struct is responsible for validating the Connection resource
// when it is created or updated.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
type ConnectionCustomValidator struct {
	reader client.Reader
	logger logr.Logger
}

var _ admission.Validator[*kubocdv1alpha1.Connection] = &ConnectionCustomValidator{}

// ValidateCreate implements admission.Validator so a webhook will be registered for the type Connection.
func (v *ConnectionCustomValidator) ValidateCreate(ctx context.Context, connection *kubocdv1alpha1.Connection) (admission.Warnings, error) {
	v.logger.Info("Validation for Connection upon creation", "name", connection.GetName())
	return nil, validateConnectionSpec(ctx, v.reader, connection.GetName(), &connection.Spec, false)
}

// ValidateUpdate implements admission.Validator so a webhook will be registered for the type Connection.
func (v *ConnectionCustomValidator) ValidateUpdate(ctx context.Context, oldObj, connection *kubocdv1alpha1.Connection) (admission.Warnings, error) {
	v.logger.Info("Validation for Connection upon update", "name", connection.GetName())
	return nil, validateConnectionSpec(ctx, v.reader, connection.GetName(), &connection.Spec, false)
}

// ValidateDelete implements admission.Validator so a webhook will be registered for the type Connection.
func (v *ConnectionCustomValidator) ValidateDelete(ctx context.Context, connection *kubocdv1alpha1.Connection) (admission.Warnings, error) {
	return nil, nil
}

// +kubebuilder:webhook:path=/validate-kubocd-kubotal-io-v1alpha1-clusterconnection,mutating=false,failurePolicy=fail,sideEffects=None,groups=kubocd.kubotal.io,resources=clusterconnections,verbs=create;update,versions=v1alpha1,name=vclusterconnection-v1alpha1.kb.io,admissionReviewVersions=v1

// ClusterConnectionCustomValidator struct is responsible for validating the ClusterConnection
// resource when it is created or updated.
//
// NOTE: The +kubebuilder:object:generate=false marker prevents controller-gen from generating DeepCopy methods,
// as this struct is used only for temporary operations and does not need to be deeply copied.
type ClusterConnectionCustomValidator struct {
	reader client.Reader
	logger logr.Logger
}

var _ admission.Validator[*kubocdv1alpha1.ClusterConnection] = &ClusterConnectionCustomValidator{}

// ValidateCreate implements admission.Validator so a webhook will be registered for the type ClusterConnection.
func (v *ClusterConnectionCustomValidator) ValidateCreate(ctx context.Context, connection *kubocdv1alpha1.ClusterConnection) (admission.Warnings, error) {
	v.logger.Info("Validation for ClusterConnection upon creation", "name", connection.GetName())
	return nil, validateConnectionSpec(ctx, v.reader, connection.GetName(), &connection.Spec, true)
}

// ValidateUpdate implements admission.Validator so a webhook will be registered for the type ClusterConnection.
func (v *ClusterConnectionCustomValidator) ValidateUpdate(ctx context.Context, oldObj, connection *kubocdv1alpha1.ClusterConnection) (admission.Warnings, error) {
	v.logger.Info("Validation for ClusterConnection upon update", "name", connection.GetName())
	return nil, validateConnectionSpec(ctx, v.reader, connection.GetName(), &connection.Spec, true)
}

// ValidateDelete implements admission.Validator so a webhook will be registered for the type ClusterConnection.
func (v *ClusterConnectionCustomValidator) ValidateDelete(ctx context.Context, connection *kubocdv1alpha1.ClusterConnection) (admission.Warnings, error) {
	return nil, nil
}
