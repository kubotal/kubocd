package controller

import (
	"context"
	"fmt"
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/connections"
	"kubocd/internal/global"
	"reflect"

	"github.com/go-logr/logr"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// ConnectionReconciler feed connectionStore (Memory storage) with connections
type ConnectionReconciler struct {
	client.Client
	record.EventRecorder
	Logger          logr.Logger
	ConnectionStore connections.ConnectionStore
}

// +kubebuilder:rbac:groups=kubocd.kubotal.io,resources=connections,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=kubocd.kubotal.io,resources=connections/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=kubocd.kubotal.io,resources=connections/finalizers,verbs=update

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.20.0/pkg/reconcile
func (r *ConnectionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := r.Logger.WithValues("namespace", req.Namespace, "name", req.Name)
	logger.V(1).Info(fmt.Sprintf("vv..............vv  %s:%s", req.NamespacedName.Namespace, req.NamespacedName.Name))
	result, err := r.reconcile2(ctx, req, logger)
	logger.V(1).Info("^^..............^^", "result", result)
	return result, err
}

func (r *ConnectionReconciler) reconcile2(ctx context.Context, req ctrl.Request, logger logr.Logger) (ctrl.Result, error) {
	// We don't use logger provided by the manager, as it is quite verbose
	//logger := log.FromContext(ctx)

	connection := &kv1alpha1.Connection{}
	err := r.Get(ctx, req.NamespacedName, connection)
	if err != nil {
		logger.V(1).Info("Unable to fetch resource. Seems deleted")
		// we'll ignore not-found errors, since they can't be fixed by an immediate requeue
		// (we'll need to wait for a new notification), and we can get them on deleted requests.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !connection.ObjectMeta.DeletionTimestamp.IsZero() {
		// Deletion is requested
		if !controllerutil.ContainsFinalizer(connection, global.FinalizerName) {
			// No finalizer at all. Nothing to do anymore
			return ctrl.Result{}, nil
		}
		previous := client.MergeFrom(connection.DeepCopy())
		r.ConnectionStore.UnregisterConnection(req.NamespacedName)
		controllerutil.RemoveFinalizer(connection, global.FinalizerName)
		logger.V(1).Info(">-> Update resource (Remove finalizer)")
		if err := r.Patch(ctx, connection, previous); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Not under deletion. Add a finalizer if not already set
	if !controllerutil.ContainsFinalizer(connection, global.FinalizerName) {
		logger.V(1).Info("Add finalizer")
		previous := client.MergeFrom(connection.DeepCopy())
		controllerutil.AddFinalizer(connection, global.FinalizerName)
		logger.V(1).Info(">-> Update resource (Add finalizer)")
		err := r.Patch(ctx, connection, previous)
		return ctrl.Result{}, err // we reschedule, to avoid an 'object has been modified' on next status update
	}
	var finalError error = nil
	previous := connection.DeepCopy()
	if connection.Spec.Disabled {
		r.ConnectionStore.UnregisterConnection(req.NamespacedName)
		if previous.Status.Phase != kv1alpha1.ConnectionPhaseDisabled {
			r.Event(connection, "Normal", "Registration", "Set in DISABLED state")
		}
		connection.Status.Phase = kv1alpha1.ConnectionPhaseDisabled
		connection.Status.Message = ""
		finalError = nil
	} else {
		err = r.ConnectionStore.RegisterConnection(connection)
		if err != nil {
			logger.V(0).Error(err, "unable to register connection", "connection", req.NamespacedName.String())
			r.Event(connection, "Warning", "Registration", err.Error())
			connection.Status.Phase = kv1alpha1.ConnectionPhaseError
			connection.Status.Message = err.Error()
			finalError = err
		} else {
			if previous.Status.Phase != kv1alpha1.ConnectionPhaseReady {
				r.Event(connection, "Normal", "Registration", "registration ok")
			}
			connection.Status.Phase = kv1alpha1.ConnectionPhaseReady
			connection.Status.Message = ""
			finalError = nil
		}
	}
	if reflect.DeepEqual(previous.Status, connection.Status) {
		// Status unmodified. End of works (Using Patch does not prevent an unnecessary round trip)
		return ctrl.Result{}, finalError
	}
	err = r.Status().Patch(ctx, connection, client.MergeFrom(previous))
	if err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, finalError
}
