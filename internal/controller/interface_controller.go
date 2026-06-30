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

// InterfaceReconciler feed connectionStore (Memory storage) with interface
type InterfaceReconciler struct {
	client.Client
	record.EventRecorder
	Logger          logr.Logger
	ConnectionStore connections.ConnectionStore
}

// +kubebuilder:rbac:groups=kubocd.kubotal.io,resources=interfaces,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=kubocd.kubotal.io,resources=interfaces/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=kubocd.kubotal.io,resources=interfaces/finalizers,verbs=update

// Reconcile is part of the main kubernetes reconciliation loop which aims to
// move the current state of the cluster closer to the desired state.
// For more details, check Reconcile and its Result here:
// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.20.0/pkg/reconcile
func (r *InterfaceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	logger := r.Logger.WithValues("namespace", req.Namespace, "name", req.Name)
	logger.V(1).Info(fmt.Sprintf("vv..............vv  %s:%s", req.NamespacedName.Namespace, req.NamespacedName.Name))
	result, err := r.reconcile2(ctx, req, logger)
	logger.V(1).Info("^^..............^^", "result", result)
	return result, err
}

func (r *InterfaceReconciler) reconcile2(ctx context.Context, req ctrl.Request, logger logr.Logger) (ctrl.Result, error) {
	// We don't use logger provided by the manager, as it is quite verbose
	//logger := log.FromContext(ctx)
	//logger := r.Logger.WithValues("namespace", req.Namespace, "name", req.Name)

	iface := &kv1alpha1.Interface{}
	err := r.Get(ctx, req.NamespacedName, iface)
	if err != nil {
		logger.V(1).Info("Unable to fetch resource. Seems deleted")
		// we'll ignore not-found errors, since they can't be fixed by an immediate requeue
		// (we'll need to wait for a new notification), and we can get them on deleted requests.
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !iface.ObjectMeta.DeletionTimestamp.IsZero() {
		// Deletion is requested
		if !controllerutil.ContainsFinalizer(iface, global.FinalizerName) {
			// No finalizer at all. Nothing to do anymore
			return ctrl.Result{}, nil
		}
		previous := client.MergeFrom(iface.DeepCopy())
		r.ConnectionStore.UnregisterInterface(iface.Name)
		controllerutil.RemoveFinalizer(iface, global.FinalizerName)
		logger.V(1).Info(">-> Update resource (Remove finalizer)")
		if err := r.Patch(ctx, iface, previous); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}
	// Not under deletion. Add a finalizer if not already set
	if !controllerutil.ContainsFinalizer(iface, global.FinalizerName) {
		logger.V(1).Info("Add finalizer")
		previous := client.MergeFrom(iface.DeepCopy())
		controllerutil.AddFinalizer(iface, global.FinalizerName)
		logger.V(1).Info(">-> Update resource (Add finalizer)")
		err := r.Patch(ctx, iface, previous)
		return ctrl.Result{}, err // we reschedule, to avoid an 'object has been modified' on next status update
	}
	previous := iface.DeepCopy()
	err = r.ConnectionStore.RegisterInterface(iface)
	if err != nil {
		logger.V(0).Error(err, "unable to register interface", "interface", iface.Name)
		r.Event(iface, "Warning", "Registration", err.Error())
		iface.Status.Phase = kv1alpha1.InterfacePhaseError
		iface.Status.Message = err.Error()
	} else {
		if previous.Status.Phase != kv1alpha1.InterfacePhaseReady {
			r.Event(iface, "Normal", "Registration", "registration ok")
		}
		iface.Status.Phase = kv1alpha1.InterfacePhaseReady
		iface.Status.Message = ""
	}
	// Record the generation we just processed (regardless of ready/error), so
	// consumers (Connections) can detect when the store holds the latest spec.
	// RegisterInterface() runs before this status patch, so observing
	// ObservedGeneration == Generation guarantees the store is up to date.
	iface.Status.ObservedGeneration = iface.Generation
	if reflect.DeepEqual(previous.Status, iface.Status) {
		// Status unmodified. End of works (Using Patch does not prevent an unnecessary round trip)
		return ctrl.Result{}, nil
	}
	err = r.Status().Patch(ctx, iface, client.MergeFrom(previous))
	if err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}
