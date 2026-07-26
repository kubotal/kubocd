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

package controller

import (
	"context"
	"fmt"
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/connections"
	"kubocd/internal/kubopackage"
	"kubocd/internal/misc"
	"reflect"
	"strings"

	"github.com/go-logr/logr"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/json"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// ConnectionReleaseLabel is set on Connections created from a package 'exposes'
// stanza, valued with the producer release name. Used to list them back
// (pruning, deletion), the ownerReference remaining the source of truth.
const ConnectionReleaseLabel = "kubocd.kubotal.io/release"

const connectionReadyReason = "ProducerReady"
const connectionNotReadyReason = "ProducerNotReady"

// handleExposedConnections creates/updates the Connections published by the
// release ('exposes' stanza of the package, already rendered in the producer
// scope), prunes the ones no longer exposed, and maintains their Ready
// condition from the readiness of this (producer) release.
func (r *ReleaseReconciler) handleExposedConnections(op *releaseOperation, rendered *kubopackage.Rendered, phase kv1alpha1.ReleasePhase) ReconcileError {
	if len(rendered.Exposes) > 0 && len(op.release.Name) > 63 {
		// The release name is the VALUE of the kubocd.kubotal.io/release label
		// on exposed Connections, and label values are capped at 63 characters.
		return NewReconcileError(fmt.Errorf("release name '%s' exceeds 63 characters and cannot label its exposed connections", op.release.Name), true, "ConnectionExpose")
	}
	desired := make(map[string]*kv1alpha1.Connection, len(rendered.Exposes))
	for idx := range rendered.Exposes {
		expose := &rendered.Exposes[idx]
		connection, err := r.buildExposedConnection(op, expose)
		if err != nil {
			return NewReconcileError(fmt.Errorf("exposes '%s': %w", expose.Name, err), false, "ConnectionExpose")
		}
		desired[connection.Name] = connection
	}
	// ------------------------------------------------ Prune no-longer-exposed Connections
	existing := &kv1alpha1.ConnectionList{}
	err := r.List(op.ctx, existing, client.InNamespace(op.release.Namespace), client.MatchingLabels{ConnectionReleaseLabel: op.release.Name})
	if err != nil {
		return NewReconcileError(fmt.Errorf("unable to list exposed connections: %w", err), false, "ConnectionExpose")
	}
	for idx := range existing.Items {
		item := &existing.Items[idx]
		if desired[item.Name] != nil {
			continue
		}
		if !metav1.IsControlledBy(item, op.release) {
			continue
		}
		op.logger.V(0).Info("Deleting no-longer-exposed connection", "connection", item.Name)
		err = r.Delete(op.ctx, item)
		if err != nil && !apierrors.IsNotFound(err) {
			return NewReconcileError(fmt.Errorf("unable to delete connection '%s': %w", item.Name, err), false, "ConnectionExpose")
		}
	}
	// ------------------------------------------------ Create or update desired Connections
	for _, connection := range desired {
		reconcileError := r.applyExposedConnection(op, connection, phase)
		if reconcileError != nil {
			return reconcileError
		}
	}
	return nil
}

// buildExposedConnection builds the desired Connection for one rendered
// expose, validating its values against the Contract.
func (r *ReleaseReconciler) buildExposedConnection(op *releaseOperation, expose *kubopackage.RenderedExpose) (*kv1alpha1.Connection, error) {
	connectionName := expose.ConnectionName(op.release.Name)
	if len(connectionName) > 253 {
		// Resource names are capped at 253 characters (DNS subdomain).
		// Failing here gives a clear error instead of a deep apiserver one.
		return nil, fmt.Errorf("resulting connection name '%s' exceeds 253 characters", connectionName)
	}
	contract := &kv1alpha1.Contract{}
	err := r.Get(op.ctx, types.NamespacedName{Name: expose.Contract}, contract)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("contract '%s' not found", expose.Contract)
		}
		return nil, err
	}
	var values *apiextensionsv1.JSON
	if len(expose.Values) > 0 {
		raw, err := json.Marshal(expose.Values)
		if err != nil {
			return nil, fmt.Errorf("unable to marshal values: %w", err)
		}
		values = &apiextensionsv1.JSON{Raw: raw}
	}
	err = connections.ValidateAgainstContract(contract, values)
	if err != nil {
		return nil, err
	}
	connection := &kv1alpha1.Connection{
		ObjectMeta: metav1.ObjectMeta{
			Name:      connectionName,
			Namespace: op.release.Namespace,
			Labels:    map[string]string{ConnectionReleaseLabel: op.release.Name},
		},
		Spec: kv1alpha1.ConnectionSpec{
			Contract: expose.Contract,
			Values:   values,
		},
	}
	if expose.SecretRef != nil {
		connection.Spec.SecretRef = &kv1alpha1.ConnectionSecretRef{Name: expose.SecretRef.Name}
	}
	err = ctrl.SetControllerReference(op.release, connection, r.Scheme())
	if err != nil {
		return nil, fmt.Errorf("unable to set owner reference: %w", err)
	}
	return connection, nil
}

// applyExposedConnection creates or updates one Connection, then aligns its
// Ready condition with the producer phase. Semantics: True on READY, False on
// ERROR and on first creation (never ready yet). Transient phases (WAIT_*)
// and SUSPENDED PRESERVE the last state: an upgrade in progress or a
// suspension does not mean the published service stopped working.
func (r *ReleaseReconciler) applyExposedConnection(op *releaseOperation, desired *kv1alpha1.Connection, phase kv1alpha1.ReleasePhase) ReconcileError {
	current := &kv1alpha1.Connection{}
	err := r.Get(op.ctx, types.NamespacedName{Namespace: desired.Namespace, Name: desired.Name}, current)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return NewReconcileError(fmt.Errorf("on connection '%s': %w", desired.Name, err), false, "ConnectionExpose")
		}
		op.logger.V(0).Info("Creating exposed connection", "connection", desired.Name)
		err = r.Create(op.ctx, desired)
		if err != nil {
			return NewReconcileError(fmt.Errorf("unable to create connection '%s': %w", desired.Name, err), false, "ConnectionExpose")
		}
		r.Event(op.release, "Normal", "ConnectionCreated", fmt.Sprintf("Created Connection %q", desired.Name))
		current = desired
	} else {
		if !metav1.IsControlledBy(current, op.release) {
			// Retriable: deleting the squatting Connection must let the release
			// recover through the standard backoff, without a manual touch.
			return NewReconcileError(fmt.Errorf("connection '%s' already exists and is not owned by this release", desired.Name), false, "ConnectionExpose")
		}
		// Merge our labels instead of replacing the whole map: users may add
		// their own labels on exposed Connections.
		mergedLabels := map[string]string{}
		for k, v := range current.Labels {
			mergedLabels[k] = v
		}
		for k, v := range desired.Labels {
			mergedLabels[k] = v
		}
		if !reflect.DeepEqual(current.Spec, desired.Spec) || !reflect.DeepEqual(current.Labels, mergedLabels) {
			patch := client.MergeFrom(current.DeepCopy())
			current.Spec = desired.Spec
			current.Labels = mergedLabels
			err = r.Patch(op.ctx, current, patch)
			if err != nil {
				return NewReconcileError(fmt.Errorf("unable to update connection '%s': %w", desired.Name, err), false, "ConnectionExpose")
			}
			op.logger.V(0).Info("Updated exposed connection", "connection", desired.Name)
		}
	}
	// ------------------------------------------------ Maintain the Ready condition
	ready := phase == kv1alpha1.ReleasePhaseReady
	// Presence of the READY condition, not emptiness of the whole list: the
	// connection controller writes its own conditions on the very same status,
	// so a non-empty list is no proof that we ever published a readiness. And
	// since an absent condition does not gate consumption, leaving it out would
	// hand an undeployed producer over to its consumers.
	neverConditioned := meta.FindStatusCondition(current.Status.Conditions, kv1alpha1.ConnectionConditionReady) == nil
	if !ready && !neverConditioned && phase != kv1alpha1.ReleasePhaseError {
		// Transient phase or suspension: preserve the last known state
		return nil
	}
	condition := exposedReadyCondition(op, ready, phase, current.Generation)
	if meta.SetStatusCondition(&current.Status.Conditions, condition) {
		err = r.Status().Update(op.ctx, current)
		if err != nil {
			return NewReconcileError(fmt.Errorf("unable to update connection '%s' status: %w", desired.Name, err), false, "ConnectionExpose")
		}
	}
	return nil
}

// exposedReadyCondition is the SINGLE builder of the Ready condition of
// exposed Connections: applyExposedConnection and
// settleExposedConnectionsNotReady must produce identical content for a given
// state, or the two writers would ping-pong the message within one reconcile.
func exposedReadyCondition(op *releaseOperation, ready bool, phase kv1alpha1.ReleasePhase, generation int64) metav1.Condition {
	return metav1.Condition{
		Type:               kv1alpha1.ConnectionConditionReady,
		Status:             misc.Ternary(ready, metav1.ConditionTrue, metav1.ConditionFalse),
		Reason:             misc.Ternary(ready, connectionReadyReason, connectionNotReadyReason),
		Message:            fmt.Sprintf("producer release '%s:%s' phase is %s", op.release.Namespace, op.release.Name, phase),
		ObservedGeneration: generation,
	}
}

// settleExposedConnectionsNotReady downgrades the Ready condition of the
// EXISTING Connections owned by this release, on transition to ERROR
// (including the early-return paths where the exposes stanza is never
// rendered). Transient WAIT_* phases and SUSPENDED preserve the last state
// (see applyExposedConnection). Best-effort: failures are logged, never
// propagated (we may already be on an error path).
func (r *ReleaseReconciler) settleExposedConnectionsNotReady(op *releaseOperation, phase kv1alpha1.ReleasePhase) {
	existing := &kv1alpha1.ConnectionList{}
	err := r.List(op.ctx, existing, client.InNamespace(op.release.Namespace), client.MatchingLabels{ConnectionReleaseLabel: op.release.Name})
	if err != nil {
		op.logger.Error(err, "unable to list exposed connections for readiness settle")
		return
	}
	for idx := range existing.Items {
		item := &existing.Items[idx]
		if !metav1.IsControlledBy(item, op.release) {
			continue
		}
		condition := exposedReadyCondition(op, false, phase, item.Generation)
		if meta.SetStatusCondition(&item.Status.Conditions, condition) {
			if err := r.Status().Update(op.ctx, item); err != nil {
				op.logger.Error(err, "unable to settle connection readiness", "connection", item.Name)
			}
		}
	}
}

// deleteExposedConnections removes the Connections owned by this release.
// Called on release deletion.
func (r *ReleaseReconciler) deleteExposedConnections(op *releaseOperation) error {
	existing := &kv1alpha1.ConnectionList{}
	err := r.List(op.ctx, existing, client.InNamespace(op.release.Namespace), client.MatchingLabels{ConnectionReleaseLabel: op.release.Name})
	if err != nil {
		return fmt.Errorf("unable to list exposed connections: %w", err)
	}
	for idx := range existing.Items {
		item := &existing.Items[idx]
		if !metav1.IsControlledBy(item, op.release) {
			continue
		}
		op.logger.V(0).Info("Deleting exposed connection", "connection", item.Name)
		err = r.Delete(op.ctx, item)
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("unable to delete connection '%s': %w", item.Name, err)
		}
	}
	return nil
}

// EnqueueConsumersOfConnection returns a watch map function enqueuing the
// releases consuming the Connection (or ClusterConnection) an event is
// received for. Used by both the controller command wiring and the tests.
func EnqueueConsumersOfConnection(store connections.ConsumerStore, logger logr.Logger) func(ctx context.Context, obj client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		key := connections.Key{Namespace: obj.GetNamespace(), Name: obj.GetName()}
		consumers := store.GetConsumers(key)
		requests := make([]reconcile.Request, 0, len(consumers))
		for _, consumer := range consumers {
			requests = append(requests, reconcile.Request{NamespacedName: consumer})
		}
		if len(requests) > 0 {
			logger.V(1).Info("connection event triggers consumer reconciliation", "connection", key.String(), "consumers", len(requests))
		}
		return requests
	}
}

// EnqueueConsumersOfSecret returns a watch map function enqueuing the releases
// impacted by a Secret event: the consumers of the connection this Secret
// backs (a password rotation must reach their local copies), or, for a copy,
// the releases it is kept alive for (an edited copy is put back in line).
// The price is a cluster-wide Secret cache, where the controller kept none so
// far: the watch cannot be narrowed, as a source Secret may sit in any
// namespace and carries no marker of ours before we copy it. The filtering is
// therefore done on the events (see ConnectionSecretPredicate), not on the
// cache.
func EnqueueConsumersOfSecret(store connections.ConsumerStore, logger logr.Logger) func(ctx context.Context, obj client.Object) []reconcile.Request {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		if obj.GetLabels()[ConnectionSecretLabel] == ConnectionSecretLabelValue {
			return connectionSecretCopyConsumers(obj)
		}
		key := connections.Key{Namespace: obj.GetNamespace(), Name: obj.GetName()}
		consumers := store.GetSecretConsumers(key)
		requests := make([]reconcile.Request, 0, len(consumers))
		for _, consumer := range consumers {
			requests = append(requests, reconcile.Request{NamespacedName: consumer})
		}
		if len(requests) > 0 {
			logger.V(1).Info("connection secret event triggers consumer reconciliation", "secret", key.String(), "consumers", len(requests))
		}
		return requests
	}
}

// connectionSecretCopyConsumers lists the releases to wake up on an event on a
// COPY: the ones recorded in its consumers annotation, plus the owners of a
// copy sharing the namespace of its release. The annotation is the only marker
// left when the copy landed in the target namespace of a release declared
// elsewhere, an ownerReference not crossing namespaces.
func connectionSecretCopyConsumers(obj client.Object) []reconcile.Request {
	requests := make([]reconcile.Request, 0, 1)
	seen := make(map[types.NamespacedName]bool)
	enqueue := func(key types.NamespacedName) {
		if seen[key] {
			return
		}
		seen[key] = true
		requests = append(requests, reconcile.Request{NamespacedName: key})
	}
	for _, consumer := range connectionSecretConsumers(obj.GetAnnotations()) {
		namespace, name, found := strings.Cut(consumer, "/")
		if !found || namespace == "" || name == "" {
			continue
		}
		enqueue(types.NamespacedName{Namespace: namespace, Name: name})
	}
	for _, owner := range obj.GetOwnerReferences() {
		if owner.Kind != "Release" || !strings.HasPrefix(owner.APIVersion, kv1alpha1.GroupVersion.Group+"/") {
			continue
		}
		enqueue(types.NamespacedName{Namespace: obj.GetNamespace(), Name: owner.Name})
	}
	return requests
}
