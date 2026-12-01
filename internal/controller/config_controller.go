// Package controller holds the operator's reconcilers.
package controller

import (
	"context"
	"sort"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	usbv1 "github.com/nr3v0/usbredir-operator/api/v1alpha1"
)

const (
	AgentName           = "usbredir-agent"
	agentServiceAccount = "usbredir-agent"
)

var agentLabels = map[string]string{"app.kubernetes.io/name": AgentName}

// ConfigReconciler turns the USBRedirConfig into the agent DaemonSet, and its device policies
// into the allowed-namespaces annotation of every USBDevice.
type ConfigReconciler struct {
	client.Client
	Namespace       string // where the operator and its agents run
	AgentImage      string
	AgentPullPolicy corev1.PullPolicy
}

// configRequest is the only thing this reconciler ever reconciles.
var configRequest = reconcile.Request{NamespacedName: types.NamespacedName{Name: usbv1.ConfigName}}

func (r *ConfigReconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	cfg := &usbv1.USBRedirConfig{}
	if err := r.Get(ctx, configRequest.NamespacedName, cfg); err != nil {
		if apierrors.IsNotFound(err) {
			// No config: no device may be attached. The DaemonSet goes with its owner.
			return ctrl.Result{}, r.annotateDevices(ctx, nil)
		}
		return ctrl.Result{}, err
	}

	ds := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Name: AgentName, Namespace: r.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, ds, func() error {
		r.agentDaemonSet(cfg, ds)
		return controllerutil.SetControllerReference(cfg, ds, r.Scheme())
	}); err != nil {
		if apierrors.IsConflict(err) { // the DaemonSet controller got in between: again
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	if err := r.annotateDevices(ctx, cfg.Spec.DevicePolicies); err != nil {
		return ctrl.Result{}, err
	}

	st := usbv1.USBRedirConfigStatus{
		ObservedGeneration: cfg.Generation,
		DesiredAgents:      ds.Status.DesiredNumberScheduled,
		ReadyAgents:        ds.Status.NumberReady,
		Conditions:         cfg.Status.Conditions,
	}
	cond := metav1.Condition{
		Type: "Available", Status: metav1.ConditionTrue, Reason: "AgentsReady",
		Message: "the agent is ready on every selected node", ObservedGeneration: cfg.Generation,
	}
	if st.ReadyAgents < st.DesiredAgents || st.DesiredAgents == 0 {
		cond.Status, cond.Reason = metav1.ConditionFalse, "AgentsNotReady"
		cond.Message = strconv.Itoa(int(st.ReadyAgents)) + " of " + strconv.Itoa(int(st.DesiredAgents)) + " agents are ready"
	}
	before := cfg.DeepCopy()
	cfg.Status = st
	meta.SetStatusCondition(&cfg.Status.Conditions, cond)
	return ctrl.Result{}, r.Status().Patch(ctx, cfg, client.MergeFrom(before))
}

func (r *ConfigReconciler) agentDaemonSet(cfg *usbv1.USBRedirConfig, ds *appsv1.DaemonSet) {
	tolerations := cfg.Spec.Tolerations
	if tolerations == nil {
		tolerations = []corev1.Toleration{{Operator: corev1.TolerationOpExists}}
	}
	hostPath := func(name, path string) corev1.Volume {
		return corev1.Volume{Name: name, VolumeSource: corev1.VolumeSource{
			HostPath: &corev1.HostPathVolumeSource{Path: path, Type: ptr.To(corev1.HostPathDirectory)},
		}}
	}
	fieldEnv := func(name, path string) corev1.EnvVar {
		return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: path},
		}}
	}
	ds.Labels = agentLabels
	ds.Spec.Selector = &metav1.LabelSelector{MatchLabels: agentLabels}
	ds.Spec.UpdateStrategy = appsv1.DaemonSetUpdateStrategy{
		Type:          appsv1.RollingUpdateDaemonSetStrategyType,
		RollingUpdate: &appsv1.RollingUpdateDaemonSet{MaxUnavailable: ptr.To(intstr.FromInt32(1))},
	}
	ds.Spec.Template.ObjectMeta.Labels = agentLabels
	spec := &ds.Spec.Template.Spec
	spec.ServiceAccountName = agentServiceAccount
	spec.NodeSelector = cfg.Spec.NodeSelector
	spec.Tolerations = tolerations
	spec.PriorityClassName = "system-node-critical"
	// Long enough for the agent to give redirected devices back to the node.
	spec.TerminationGracePeriodSeconds = ptr.To(int64(20))
	spec.Volumes = []corev1.Volume{hostPath("usb", "/dev/bus/usb")}
	spec.Containers = []corev1.Container{{
		Name:            "agent",
		Image:           r.AgentImage,
		ImagePullPolicy: r.AgentPullPolicy,
		Args:            []string{"agent"},
		Env: []corev1.EnvVar{
			fieldEnv("NODE_NAME", "spec.nodeName"),
		},
		// Privileged for the USB device nodes: the device cgroup of an unprivileged container
		// does not let it open them, and hot-plugged devices get new node numbers.
		SecurityContext: &corev1.SecurityContext{Privileged: ptr.To(true), RunAsUser: ptr.To(int64(0))},
		VolumeMounts: []corev1.VolumeMount{{
			Name: "usb", MountPath: "/dev/bus/usb",
		}},
		Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("10m"),
			corev1.ResourceMemory: resource.MustParse("32Mi"),
		}},
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
	}}
}

// AllowedNamespaces evaluates the policies for one device: sorted namespaces, or ["*"].
func AllowedNamespaces(policies []usbv1.DevicePolicy, st *usbv1.USBDeviceStatus) []string {
	set := map[string]bool{}
	for _, p := range policies {
		if !p.Matches(st) {
			continue
		}
		for _, ns := range p.Namespaces {
			if ns == "*" {
				return []string{"*"}
			}
			set[ns] = true
		}
	}
	out := make([]string, 0, len(set))
	for ns := range set {
		out = append(out, ns)
	}
	sort.Strings(out)
	return out
}

func (r *ConfigReconciler) annotateDevices(ctx context.Context, policies []usbv1.DevicePolicy) error {
	var devs usbv1.USBDeviceList
	if err := r.List(ctx, &devs); err != nil {
		return err
	}
	for i := range devs.Items {
		dev := &devs.Items[i]
		if dev.Status.VendorID == "" {
			continue // just created, the agent has not reported yet
		}
		want := strings.Join(AllowedNamespaces(policies, &dev.Status), ",")
		if have, ok := dev.Annotations[usbv1.AnnotationAllowedNamespaces]; ok && have == want {
			continue
		}
		before := dev.DeepCopy()
		if dev.Annotations == nil {
			dev.Annotations = map[string]string{}
		}
		dev.Annotations[usbv1.AnnotationAllowedNamespaces] = want
		if err := r.Patch(ctx, dev, client.MergeFrom(before)); err != nil && !apierrors.IsNotFound(err) {
			return err
		}
	}
	return nil
}

func (r *ConfigReconciler) SetupWithManager(mgr ctrl.Manager) error {
	toConfig := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{configRequest}
	})
	return ctrl.NewControllerManagedBy(mgr).
		Named("usbredirconfig").
		For(&usbv1.USBRedirConfig{}).
		Owns(&appsv1.DaemonSet{}).
		Watches(&usbv1.USBDevice{}, toConfig).
		Complete(r)
}
