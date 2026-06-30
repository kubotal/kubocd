package controller

import (
	"context"
	kv1alpha1 "kubocd/api/v1alpha1"
	"kubocd/internal/connections"
	"kubocd/internal/global"
	"kubocd/internal/misc"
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

func (r *ConnectionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	// We don't use logger provided by the manager, as it is quite verbose
	//logger := log.FromContext(ctx)
	logger := r.Logger.WithValues("namespace", req.Namespace, "name", req.Name)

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
	if !misc.BoolPtrTrue(connection.Spec.Enabled) {
		r.ConnectionStore.UnregisterConnection(req.NamespacedName)
		return ctrl.Result{}, nil
	}
	previous := connection.DeepCopy()
	err = r.ConnectionStore.RegisterConnection(connection)
	if err != nil {
		logger.V(0).Error(err, "unable to register connection", "connection", req.NamespacedName.String())
		r.Event(connection, "Warning", "Registration", err.Error())
		connection.Status.Phase = kv1alpha1.ConnectionPhaseError
		connection.Status.Message = err.Error()
	} else {
		connection.Status.Phase = kv1alpha1.ConnectionPhaseReady
		connection.Status.Message = ""
	}
	if reflect.DeepEqual(previous.Status, connection.Status) {
		// Status unmodified. End of works (Using Patch does not prevent an unnecessary round trip)
		return ctrl.Result{}, nil
	}
	err = r.Status().Patch(ctx, connection, client.MergeFrom(previous))
	if err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}
