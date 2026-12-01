// Package v1alpha1 contains the usbredir.openshift.works/v1alpha1 API.
// +kubebuilder:object:generate=true
// +groupName=usbredir.openshift.works
package v1alpha1

import (
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/scheme"
)

var (
	GroupVersion  = schema.GroupVersion{Group: "usbredir.openshift.works", Version: "v1alpha1"}
	SchemeBuilder = &scheme.Builder{GroupVersion: GroupVersion}
	AddToScheme   = SchemeBuilder.AddToScheme
)

const (
	// LabelNode is set on every USBDevice to the full name of the node it is plugged into.
	LabelNode = "usbredir.openshift.works/node"
	// AnnotationAllowedNamespaces is maintained by the operator on every USBDevice: the
	// comma-separated namespaces whose VMs may attach it ("*" for all, empty for none).
	AnnotationAllowedNamespaces = "usbredir.openshift.works/allowed-namespaces"
	// ConfigName is the name of the singleton USBRedirConfig.
	ConfigName = "cluster"
)
