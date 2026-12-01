package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ---------------------------------------------------------------------------------------------
// USBRedirConfig
// ---------------------------------------------------------------------------------------------

// DevicePolicy allows the VMs of some namespaces to attach the USB devices it matches.
// A USB device nobody allowed cannot be attached by anyone.
type DevicePolicy struct {
	// vendorID is the USB vendor ID, four hex digits (e.g. "0529").
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{4}$`
	VendorID string `json:"vendorID"`
	// productID is the USB product ID, four hex digits. Empty matches every product of the vendor.
	// +kubebuilder:validation:Pattern=`^([0-9a-f]{4})?$`
	// +optional
	ProductID string `json:"productID,omitempty"`
	// serial restricts the policy to the device with this serial number.
	// +optional
	Serial string `json:"serial,omitempty"`
	// nodeName restricts the policy to devices plugged into this node.
	// +optional
	NodeName string `json:"nodeName,omitempty"`
	// namespaces whose VMs may attach the matching devices. "*" allows every namespace.
	// +kubebuilder:validation:MinItems=1
	Namespaces []string `json:"namespaces"`
}

// USBRedirConfigSpec configures the node agents.
type USBRedirConfigSpec struct {
	// nodeSelector selects the nodes that run the agent. Empty selects every node.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// tolerations of the agent pods. Defaults to tolerating every taint, because a USB
	// stick does not care that its node is a control plane node.
	// +optional
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
	// devicePolicies decide which namespaces may attach which USB devices.
	// +optional
	DevicePolicies []DevicePolicy `json:"devicePolicies,omitempty"`
}

type USBRedirConfigStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// desiredAgents is the number of nodes that should run the agent.
	// +optional
	DesiredAgents int32 `json:"desiredAgents"`
	// readyAgents is the number of nodes whose agent is ready.
	// +optional
	ReadyAgents int32 `json:"readyAgents"`
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// USBRedirConfig is the cluster-wide USB redirection configuration. Only the one named "cluster" is used.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'cluster'",message="USBRedirConfig must be named 'cluster'"
// +kubebuilder:printcolumn:name="Desired",type=integer,JSONPath=`.status.desiredAgents`
// +kubebuilder:printcolumn:name="Ready",type=integer,JSONPath=`.status.readyAgents`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type USBRedirConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   USBRedirConfigSpec   `json:"spec,omitempty"`
	Status USBRedirConfigStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type USBRedirConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []USBRedirConfig `json:"items"`
}

// ---------------------------------------------------------------------------------------------
// USBDevice
// ---------------------------------------------------------------------------------------------

type USBInterface struct {
	Number   int32  `json:"number"`
	Class    string `json:"class"`
	SubClass string `json:"subClass"`
	Protocol string `json:"protocol"`
	// driver is the node's kernel driver bound to the interface, if any.
	// +optional
	Driver string `json:"driver,omitempty"`
}

// RedirectionRef names the USBRedirection a device is redirected for.
type RedirectionRef struct {
	Namespace string `json:"namespace"`
	// name of the USBRedirection.
	Name string `json:"name"`
	// vmName is the virtual machine the device is plugged into.
	VMName string `json:"vmName"`
	// since is when the device was plugged into the virtual machine.
	Since metav1.Time `json:"since"`
}

// USBDeviceStatus is reported by the agent on the device's node.
type USBDeviceStatus struct {
	NodeName string `json:"nodeName,omitempty"`
	// busID is the device's position on the node's USB bus (e.g. "1-3.2"). It changes when
	// the device moves to another port.
	BusID     string `json:"busID,omitempty"`
	BusNum    int32  `json:"busNum,omitempty"`
	DevNum    int32  `json:"devNum,omitempty"`
	VendorID  string `json:"vendorID,omitempty"`
	ProductID string `json:"productID,omitempty"`
	// +optional
	Manufacturer string `json:"manufacturer,omitempty"`
	// +optional
	Product string `json:"product,omitempty"`
	// +optional
	Serial string `json:"serial,omitempty"`
	// deviceClass is the USB device class, two hex digits.
	DeviceClass string `json:"deviceClass,omitempty"`
	// speed in Mbit/s, as the node's kernel reports it.
	// +optional
	Speed string `json:"speed,omitempty"`
	// +optional
	// +listType=atomic
	Interfaces []USBInterface `json:"interfaces,omitempty"`
	// redirection is set while the device is plugged into a virtual machine.
	// +optional
	Redirection *RedirectionRef `json:"redirection,omitempty"`
	// message says why the last attempt to plug the device into a virtual machine failed or
	// ended. Empty while it is plugged in.
	// +optional
	Message string `json:"message,omitempty"`
}

// USBDevice is a USB device plugged into a node. The node agents create, update and delete
// these; they are an inventory, not something to create by hand.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster
// +kubebuilder:printcolumn:name="Node",type=string,JSONPath=`.status.nodeName`
// +kubebuilder:printcolumn:name="BusID",type=string,JSONPath=`.status.busID`
// +kubebuilder:printcolumn:name="Vendor",type=string,JSONPath=`.status.vendorID`
// +kubebuilder:printcolumn:name="Product",type=string,JSONPath=`.status.productID`
// +kubebuilder:printcolumn:name="Description",type=string,JSONPath=`.status.product`
// +kubebuilder:printcolumn:name="Serial",type=string,JSONPath=`.status.serial`,priority=1
// +kubebuilder:printcolumn:name="VM",type=string,JSONPath=`.status.redirection.vmName`
type USBDevice struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Status USBDeviceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type USBDeviceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []USBDevice `json:"items"`
}

// ---------------------------------------------------------------------------------------------
// USBRedirection
// ---------------------------------------------------------------------------------------------

// DeviceSelector picks one USB device. Either name the USBDevice, or describe the device so
// that the redirection keeps working when the device moves to another port or node.
// +kubebuilder:validation:XValidation:rule="has(self.name) != has(self.vendorID)",message="set either name or vendorID"
type DeviceSelector struct {
	// name of a USBDevice. It pins the redirection to one port of one node.
	// +optional
	Name string `json:"name,omitempty"`
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{4}$`
	// +optional
	VendorID string `json:"vendorID,omitempty"`
	// +kubebuilder:validation:Pattern=`^[0-9a-f]{4}$`
	// +optional
	ProductID string `json:"productID,omitempty"`
	// +optional
	Serial string `json:"serial,omitempty"`
	// +optional
	NodeName string `json:"nodeName,omitempty"`
}

type USBRedirectionSpec struct {
	// vmName is the VirtualMachine, in this namespace, that gets the device.
	// +kubebuilder:validation:MinLength=1
	VMName string `json:"vmName"`
	// device selects the USB device.
	Device DeviceSelector `json:"device"`
}

// +kubebuilder:validation:Enum=Pending;Connecting;Attached
type RedirectionPhase string

const (
	// PhasePending: nothing can be done yet; status.message says what is missing.
	PhasePending RedirectionPhase = "Pending"
	// PhaseConnecting: the agent on the device's node is plugging the device into the VM.
	PhaseConnecting RedirectionPhase = "Connecting"
	// PhaseAttached: the device is plugged into the VM.
	PhaseAttached RedirectionPhase = "Attached"
)

type USBRedirectionStatus struct {
	// +optional
	Phase RedirectionPhase `json:"phase,omitempty"`
	// +optional
	Message string `json:"message,omitempty"`
	// deviceName is the USBDevice this redirection holds, also while the VM is not running.
	// A device is held by one redirection.
	// +optional
	DeviceName string `json:"deviceName,omitempty"`
	// +optional
	NodeName string `json:"nodeName,omitempty"`
	// +optional
	BusID string `json:"busID,omitempty"`
	// +optional
	VendorID string `json:"vendorID,omitempty"`
	// +optional
	ProductID string `json:"productID,omitempty"`
}

// USBRedirection plugs one USB device of a node into one virtual machine. The device shows up
// on the VM's USB controller; the guest needs no software for it. The VM needs
// spec.template.spec.domain.devices.clientPassthrough.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=usbredir
// +kubebuilder:printcolumn:name="VM",type=string,JSONPath=`.spec.vmName`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Device",type=string,JSONPath=`.status.deviceName`
// +kubebuilder:printcolumn:name="Node",type=string,JSONPath=`.status.nodeName`
// +kubebuilder:printcolumn:name="Message",type=string,JSONPath=`.status.message`
type USBRedirection struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   USBRedirectionSpec   `json:"spec"`
	Status USBRedirectionStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true
type USBRedirectionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []USBRedirection `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&USBRedirConfig{}, &USBRedirConfigList{},
		&USBDevice{}, &USBDeviceList{},
		&USBRedirection{}, &USBRedirectionList{},
	)
}

// Matches reports whether the policy covers the device.
func (p DevicePolicy) Matches(d *USBDeviceStatus) bool {
	return p.VendorID == d.VendorID &&
		(p.ProductID == "" || p.ProductID == d.ProductID) &&
		(p.Serial == "" || p.Serial == d.Serial) &&
		(p.NodeName == "" || p.NodeName == d.NodeName)
}
