package controller

import (
	"context"
	"fmt"
	"reflect"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	usbv1 "github.com/nr3v0/usbredir-operator/api/v1alpha1"
)

// VMIGVK is KubeVirt's running virtual machine. Read as unstructured: the operator needs two
// fields of it and no compile-time dependency on KubeVirt.
var VMIGVK = schema.GroupVersionKind{Group: "kubevirt.io", Version: "v1", Kind: "VirtualMachineInstance"}

// RedirectionReconciler decides which device a USBRedirection holds and whether its VM is
// ready to take it. The agent on the device's node reads the result from the redirection's
// status and does the plugging in.
type RedirectionReconciler struct {
	client.Client
}

func (r *RedirectionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	red := &usbv1.USBRedirection{}
	if err := r.Get(ctx, req.NamespacedName, red); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if red.DeletionTimestamp != nil {
		return ctrl.Result{}, nil
	}
	st, err := r.resolve(ctx, red)
	if err != nil {
		return ctrl.Result{}, err
	}
	if reflect.DeepEqual(red.Status, *st) {
		return ctrl.Result{}, nil
	}
	before := red.DeepCopy()
	red.Status = *st
	return ctrl.Result{}, r.Status().Patch(ctx, red, client.MergeFrom(before))
}

func pending(msg string, args ...any) *usbv1.USBRedirectionStatus {
	return &usbv1.USBRedirectionStatus{Phase: usbv1.PhasePending, Message: fmt.Sprintf(msg, args...)}
}

func selects(sel *usbv1.DeviceSelector, dev *usbv1.USBDevice) bool {
	if sel.Name != "" {
		return sel.Name == dev.Name
	}
	st := &dev.Status
	return sel.VendorID == st.VendorID &&
		(sel.ProductID == "" || sel.ProductID == st.ProductID) &&
		(sel.Serial == "" || sel.Serial == st.Serial) &&
		(sel.NodeName == "" || sel.NodeName == st.NodeName)
}

// older reports whether a was created before b; the older redirection wins a device.
func older(a, b *usbv1.USBRedirection) bool {
	if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
		return a.CreationTimestamp.Before(&b.CreationTimestamp)
	}
	return a.Namespace+"/"+a.Name < b.Namespace+"/"+b.Name
}

// resolve computes the status of the redirection.
func (r *RedirectionReconciler) resolve(ctx context.Context, red *usbv1.USBRedirection) (*usbv1.USBRedirectionStatus, error) {
	cfg := &usbv1.USBRedirConfig{}
	if err := r.Get(ctx, types.NamespacedName{Name: usbv1.ConfigName}, cfg); err != nil {
		if apierrors.IsNotFound(err) {
			return pending("USB redirection is not set up: there is no USBRedirConfig named %q", usbv1.ConfigName), nil
		}
		return nil, err
	}
	var devs usbv1.USBDeviceList
	if err := r.List(ctx, &devs); err != nil {
		return nil, err
	}
	var all usbv1.USBRedirectionList
	if err := r.List(ctx, &all); err != nil {
		return nil, err
	}
	// Devices held by another redirection. Two redirections can pick the same device at the
	// same moment; then the older one keeps it.
	held := map[string]bool{}
	for i := range all.Items {
		o := &all.Items[i]
		if o.UID == red.UID || o.DeletionTimestamp != nil || o.Status.DeviceName == "" {
			continue
		}
		if red.Status.DeviceName == o.Status.DeviceName && older(red, o) {
			continue
		}
		held[o.Status.DeviceName] = true
	}

	var dev *usbv1.USBDevice
	matched, denied := 0, 0
	for i := range devs.Items {
		d := &devs.Items[i]
		if d.Status.VendorID == "" || !selects(&red.Spec.Device, d) {
			continue
		}
		matched++
		allowed := AllowedNamespaces(cfg.Spec.DevicePolicies, &d.Status)
		if !slices.Contains(allowed, "*") && !slices.Contains(allowed, red.Namespace) {
			denied++
			continue
		}
		if held[d.Name] {
			continue
		}
		// Stay with the device already held, otherwise take the first by name.
		if dev == nil || d.Name == red.Status.DeviceName || (dev.Name != red.Status.DeviceName && d.Name < dev.Name) {
			dev = d
		}
	}
	switch {
	case matched == 0:
		return pending("no such USB device is plugged into a node running the agent"), nil
	case denied == matched:
		return pending("namespace %q is not allowed to use this USB device (see devicePolicies of USBRedirConfig %q)", red.Namespace, usbv1.ConfigName), nil
	case dev == nil:
		return pending("the USB device is held by another USBRedirection"), nil
	}

	// The device is this redirection's from here on, whatever state the VM is in.
	st := &usbv1.USBRedirectionStatus{
		Phase:      usbv1.PhasePending,
		DeviceName: dev.Name,
		NodeName:   dev.Status.NodeName,
		BusID:      dev.Status.BusID,
		VendorID:   dev.Status.VendorID,
		ProductID:  dev.Status.ProductID,
	}
	vmi := &unstructured.Unstructured{}
	vmi.SetGroupVersionKind(VMIGVK)
	if err := r.Get(ctx, types.NamespacedName{Namespace: red.Namespace, Name: red.Spec.VMName}, vmi); err != nil {
		if apierrors.IsNotFound(err) {
			st.Message = fmt.Sprintf("virtual machine %q is not running", red.Spec.VMName)
			return st, nil
		}
		return nil, err
	}
	_, enabled, _ := unstructured.NestedMap(vmi.Object, "spec", "domain", "devices", "clientPassthrough")
	phase, _, _ := unstructured.NestedString(vmi.Object, "status", "phase")
	ref := dev.Status.Redirection
	switch {
	case !enabled:
		st.Message = fmt.Sprintf("virtual machine %q runs without USB redirection: set spec.template.spec.domain.devices.clientPassthrough to {} and restart it", red.Spec.VMName)
	case phase != "Running" || vmi.GetDeletionTimestamp() != nil:
		st.Message = fmt.Sprintf("virtual machine %q is not running", red.Spec.VMName)
	case ref != nil && ref.Namespace == red.Namespace && ref.Name == red.Name:
		st.Phase = usbv1.PhaseAttached
	default:
		st.Phase = usbv1.PhaseConnecting
		st.Message = dev.Status.Message
	}
	return st, nil
}

func (r *RedirectionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// Any device or policy change can move any redirection, and a device freed by one
	// redirection may be what another one waits for.
	all := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, _ client.Object) []reconcile.Request {
		var list usbv1.USBRedirectionList
		if err := r.List(ctx, &list); err != nil {
			return nil
		}
		reqs := make([]reconcile.Request, 0, len(list.Items))
		for i := range list.Items {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
		}
		return reqs
	})
	// A VM started, stopped or migrated. The VMI has the name of its VM.
	byVMI := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
		var list usbv1.USBRedirectionList
		if err := r.List(ctx, &list, client.InNamespace(o.GetNamespace())); err != nil {
			return nil
		}
		var reqs []reconcile.Request
		for i := range list.Items {
			if list.Items[i].Spec.VMName == o.GetName() {
				reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
			}
		}
		return reqs
	})
	vmi := &unstructured.Unstructured{}
	vmi.SetGroupVersionKind(VMIGVK)
	return ctrl.NewControllerManagedBy(mgr).
		Named("usbredirection").
		For(&usbv1.USBRedirection{}).
		Watches(&usbv1.USBRedirection{}, all).
		Watches(&usbv1.USBDevice{}, all).
		Watches(&usbv1.USBRedirConfig{}, all).
		Watches(vmi, byVMI).
		Complete(r)
}
