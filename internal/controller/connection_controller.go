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
	"kubocd/internal/misc"
	"net"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// defaultProbeTimeout bounds ONE tcp probe: an unreachable host must not hold
// the reconcile of a connection longer than a human would wait in front of it.
const defaultProbeTimeout = 3 * time.Second

// defaultProbeInterval is the re-probe period of a validated connection.
const defaultProbeInterval = 5 * time.Minute

// invalidRetryInterval re-checks a connection whose credentials are missing
// faster than the probe period: the fix (creating the Secret) happens in
// another namespace, on an object this controller does not watch.
const invalidRetryInterval = 30 * time.Second

const (
	connectionSecretValidReason    = "SecretValid"
	connectionNoCredentialsReason  = "NoCredentialsDeclared"
	connectionNoSecretRefReason    = "NoSecretRef"
	connectionSecretNotFoundReason = "SecretNotFound"
	connectionMissingKeysReason    = "MissingKeys"
	connectionBadContractReason    = "ContractInvalid"
	connectionProbeOkReason        = "ProbeSucceeded"
	connectionProbeFailedReason    = "ProbeFailed"
)

// ConnectionReconciler validates Connections and ClusterConnections: their
// credentials must be there, and the service they publish should answer.
// Both kinds share their spec, their status and this reconciler; only the
// namespace the Secret is looked up in differs.
type ConnectionReconciler struct {
	client.Client
	record.EventRecorder
	Logger logr.Logger
	// ProbeTimeout bounds one probe (defaultProbeTimeout when zero)
	ProbeTimeout time.Duration
	// ProbeInterval is the re-probe period (defaultProbeInterval when zero)
	ProbeInterval time.Duration
	// DialContext is the probe primitive. Injectable, so tests do not have to
	// bind a real listener.
	DialContext func(ctx context.Context, network, address string) (net.Conn, error)
}

// +kubebuilder:rbac:groups=kubocd.kubotal.io,resources=clusterconnections/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch

func (r *ConnectionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := r.Logger.WithValues("namespace", req.Namespace, "name", req.Name)
	// An empty namespace can only come from the ClusterConnection controller:
	// a namespaced Connection always has one.
	if req.Namespace == "" {
		connection := &kv1alpha1.ClusterConnection{}
		if err := r.Get(ctx, req.NamespacedName, connection); err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
		secretNamespace := ""
		if connection.Spec.SecretRef != nil {
			secretNamespace = connection.Spec.SecretRef.Namespace
		}
		return r.reconcileConnection(ctx, logger, connection, &connection.Spec, &connection.Status, secretNamespace)
	}
	connection := &kv1alpha1.Connection{}
	if err := r.Get(ctx, req.NamespacedName, connection); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	return r.reconcileConnection(ctx, logger, connection, &connection.Spec, &connection.Status, connection.Namespace)
}

// reconcileConnection writes the status of one connection. It NEVER touches the
// Ready condition: on a Connection published by an 'exposes' stanza that one
// belongs to the release controller, and two writers on a single condition
// would rewrite each other forever.
func (r *ConnectionReconciler) reconcileConnection(ctx context.Context, logger logr.Logger, object client.Object, spec *kv1alpha1.ConnectionSpec, status *kv1alpha1.ConnectionStatus, secretNamespace string) (ctrl.Result, error) {
	original := status.DeepCopy()
	valid, err := r.checkSecret(ctx, spec, secretNamespace, status, object.GetGeneration())
	if err != nil {
		return ctrl.Result{}, err
	}
	r.probe(ctx, logger, spec, status, object.GetGeneration())
	if !reflect.DeepEqual(original, status) {
		if err := r.Status().Update(ctx, object); err != nil {
			return ctrl.Result{}, err
		}
	}
	if !valid {
		return ctrl.Result{RequeueAfter: invalidRetryInterval}, nil
	}
	return ctrl.Result{RequeueAfter: r.probeInterval()}, nil
}

// checkSecret is the verification which can never be skipped: a connection
// whose credentials are absent must not be selectable. Returns false when the
// connection must be gated; a non-nil error is an API failure, to be retried.
func (r *ConnectionReconciler) checkSecret(ctx context.Context, spec *kv1alpha1.ConnectionSpec, secretNamespace string, status *kv1alpha1.ConnectionStatus, generation int64) (bool, error) {
	contract := &kv1alpha1.Contract{}
	err := r.Get(ctx, types.NamespacedName{Name: spec.Contract}, contract)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return false, err
		}
		return setSecretValid(status, generation, false, connectionBadContractReason, fmt.Sprintf("contract '%s' not found", spec.Contract)), nil
	}
	declared, required, err := connections.ContractSecretKeys(contract)
	if err != nil {
		return setSecretValid(status, generation, false, connectionBadContractReason, err.Error()), nil
	}
	if spec.SecretRef == nil {
		if len(required) > 0 {
			return setSecretValid(status, generation, false, connectionNoSecretRefReason,
				fmt.Sprintf("contract '%s' requires the key(s) [%s] but the connection has no secretRef", spec.Contract, strings.Join(required, ", "))), nil
		}
		return setSecretValid(status, generation, true, connectionNoCredentialsReason,
			fmt.Sprintf("contract '%s' declares no required credential", spec.Contract)), nil
	}
	if secretNamespace == "" {
		// Same guard as the resolver: the webhook enforces it, but it ships in
		// a separate chart and may simply not be installed.
		return setSecretValid(status, generation, false, connectionNoSecretRefReason,
			"secretRef.namespace is required (no namespace to resolve the Secret in)"), nil
	}
	secret := &corev1.Secret{}
	err = r.Get(ctx, types.NamespacedName{Namespace: secretNamespace, Name: spec.SecretRef.Name}, secret)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return false, err
		}
		return setSecretValid(status, generation, false, connectionSecretNotFoundReason,
			fmt.Sprintf("secret '%s/%s' not found", secretNamespace, spec.SecretRef.Name)), nil
	}
	missing := make([]string, 0, len(required))
	for _, key := range required {
		if _, found := secret.Data[key]; !found {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		return setSecretValid(status, generation, false, connectionMissingKeysReason,
			fmt.Sprintf("secret '%s/%s' is missing the key(s) [%s] declared by contract '%s'", secretNamespace, spec.SecretRef.Name, strings.Join(missing, ", "), spec.Contract)), nil
	}
	return setSecretValid(status, generation, true, connectionSecretValidReason,
		fmt.Sprintf("secret '%s/%s' carries the %d key(s) declared by contract '%s'", secretNamespace, spec.SecretRef.Name, len(declared), spec.Contract)), nil
}

// setSecretValid writes the SecretValid condition and returns the validity, so
// callers read as a single expression.
func setSecretValid(status *kv1alpha1.ConnectionStatus, generation int64, valid bool, reason string, message string) bool {
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type:               kv1alpha1.ConnectionConditionSecretValid,
		Status:             boolToConditionStatus(valid),
		Reason:             reason,
		Message:            message,
		ObservedGeneration: generation,
	})
	return valid
}

// probe checks that the published service accepts a TCP connection. Purely
// generic: 'host' and 'port' are the only values it knows about, a contract
// naming its endpoint otherwise is simply not probed.
func (r *ConnectionReconciler) probe(ctx context.Context, logger logr.Logger, spec *kv1alpha1.ConnectionSpec, status *kv1alpha1.ConnectionStatus, generation int64) {
	host, port, probeable := probeTarget(spec)
	if !probeable {
		// Nothing to probe: a leftover Reachable condition would keep asserting
		// a state nobody verifies anymore.
		meta.RemoveStatusCondition(&status.Conditions, kv1alpha1.ConnectionConditionReachable)
		status.LastProbeTime = nil
		return
	}
	address := net.JoinHostPort(host, port)
	probeCtx, cancel := context.WithTimeout(ctx, r.probeTimeout())
	defer cancel()
	conn, err := r.dial(probeCtx, "tcp", address)
	status.LastProbeTime = &metav1.Time{Time: time.Now()}
	reachable := err == nil
	message := fmt.Sprintf("%s accepts connections", address)
	if err != nil {
		logger.V(1).Info("connection probe failed", "address", address, "error", err.Error())
		message = fmt.Sprintf("%s is not reachable: %s", address, err.Error())
	} else {
		_ = conn.Close()
	}
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{
		Type:               kv1alpha1.ConnectionConditionReachable,
		Status:             boolToConditionStatus(reachable),
		Reason:             misc.Ternary(reachable, connectionProbeOkReason, connectionProbeFailedReason),
		Message:            message,
		ObservedGeneration: generation,
	})
}

func (r *ConnectionReconciler) dial(ctx context.Context, network string, address string) (net.Conn, error) {
	if r.DialContext != nil {
		return r.DialContext(ctx, network, address)
	}
	dialer := &net.Dialer{}
	return dialer.DialContext(ctx, network, address)
}

func (r *ConnectionReconciler) probeTimeout() time.Duration {
	if r.ProbeTimeout > 0 {
		return r.ProbeTimeout
	}
	return defaultProbeTimeout
}

func (r *ConnectionReconciler) probeInterval() time.Duration {
	if r.ProbeInterval > 0 {
		return r.ProbeInterval
	}
	return defaultProbeInterval
}

// probeTarget extracts the endpoint to probe from the connection values.
// The port is accepted as a number or as a string: contracts model it both
// ways, and refusing one of them would silently stop probing half of them.
func probeTarget(spec *kv1alpha1.ConnectionSpec) (host string, port string, ok bool) {
	values, err := connections.JsonToMap(spec.Values)
	if err != nil {
		return "", "", false
	}
	host, _ = values["host"].(string)
	if host == "" {
		return "", "", false
	}
	switch value := values["port"].(type) {
	case int64:
		port = strconv.FormatInt(value, 10)
	case float64:
		port = strconv.FormatInt(int64(value), 10)
	case string:
		port = value
	}
	if port == "" {
		return "", "", false
	}
	return host, port, true
}

func boolToConditionStatus(value bool) metav1.ConditionStatus {
	return misc.Ternary(value, metav1.ConditionTrue, metav1.ConditionFalse)
}
