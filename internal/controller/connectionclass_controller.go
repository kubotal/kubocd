package controller

import (
	"context"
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

// ConnectionClassReconciler feed connectionStore (Memory storage) with connectionClass
type ConnectionClassReconciler struct {
	client.Client
	record.EventRecorder
	Logger          logr.Logger
	ConnectionStore connections.ConnectionStore
}

func (r *ConnectionClassReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	// We don't use logger provided by the manager, as it is quite verbose
	//logger := log.FromContext(ctx)
	logger := r.Logger.WithValues("namespace", req.Namespace, "name", req.Name)

	connectionClass := &kv1alpha1.ConnectionClass{}
	err := r.Get(ctx, req.NamespacedName, connectionClass)
	if err != nil {
		logger.V(1).Info("Unable to fetch resource. Seems deleted")
		// we'll ignore not-found errors, since they can't be fixed by an immediate requeue
		// (we'll need to wait for a new notification), and we can get them on deleted requests.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !connectionClass.ObjectMeta.DeletionTimestamp.IsZero() {
		// Deletion is requested
		if !controllerutil.ContainsFinalizer(connectionClass, global.FinalizerName) {
			// No finalizer at all. Nothing to do anymore
			return ctrl.Result{}, nil
		}
		previous := client.MergeFrom(connectionClass.DeepCopy())
		r.ConnectionStore.UnregisterConnectionClass(connectionClass.Name)
		controllerutil.RemoveFinalizer(connectionClass, global.FinalizerName)
		logger.V(1).Info(">-> Update resource (Remove finalizer)")
		if err := r.Patch(ctx, connectionClass, previous); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	// Not under deletion. Add a finalizer if not already set
	if !controllerutil.ContainsFinalizer(connectionClass, global.FinalizerName) {
		logger.V(1).Info("Add finalizer")
		previous := client.MergeFrom(connectionClass.DeepCopy())
		controllerutil.AddFinalizer(connectionClass, global.FinalizerName)
		logger.V(1).Info(">-> Update resource (Add finalizer)")
		err := r.Patch(ctx, connectionClass, previous)
		return ctrl.Result{}, err // we reschedule, to avoid an 'object has been modified' on next status update
	}
	previous := connectionClass.DeepCopy()
	err = r.ConnectionStore.RegisterConnectionClass(connectionClass)
	if err != nil {
		logger.V(0).Error(err, "unable to register connection class", "connectionClass", connectionClass.Name)
		r.Event(connectionClass, "Warning", "Registration", err.Error())
		connectionClass.Status.Phase = kv1alpha1.ConnectionClassPhaseError
		connectionClass.Status.Message = err.Error()
	} else {
		connectionClass.Status.Phase = kv1alpha1.ConnectionClassPhaseReady
		connectionClass.Status.Message = ""
	}
	if reflect.DeepEqual(previous.Status, connectionClass.Status) {
		// Status unmodified. End of works (Using Patch does not prevent an unnecessary round trip)
		return ctrl.Result{}, nil
	}
	err = r.Status().Patch(ctx, connectionClass, client.MergeFrom(previous))
	if err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}
