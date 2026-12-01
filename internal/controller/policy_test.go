package controller

import (
	"reflect"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	usbv1 "github.com/nr3v0/usbredir-operator/api/v1alpha1"
)

func TestAllowedNamespaces(t *testing.T) {
	dongle := &usbv1.USBDeviceStatus{VendorID: "0529", ProductID: "0001", Serial: "A1", NodeName: "worker-1"}
	for name, tc := range map[string]struct {
		policies []usbv1.DevicePolicy
		want     []string
	}{
		"no policy, no access": {nil, []string{}},
		"other vendor":         {[]usbv1.DevicePolicy{{VendorID: "1234", Namespaces: []string{"a"}}}, []string{}},
		"whole vendor":         {[]usbv1.DevicePolicy{{VendorID: "0529", Namespaces: []string{"b", "a"}}}, []string{"a", "b"}},
		"other product":        {[]usbv1.DevicePolicy{{VendorID: "0529", ProductID: "0002", Namespaces: []string{"a"}}}, []string{}},
		"other serial":         {[]usbv1.DevicePolicy{{VendorID: "0529", Serial: "B2", Namespaces: []string{"a"}}}, []string{}},
		"other node":           {[]usbv1.DevicePolicy{{VendorID: "0529", NodeName: "worker-2", Namespaces: []string{"a"}}}, []string{}},
		"policies add up": {[]usbv1.DevicePolicy{
			{VendorID: "0529", Serial: "A1", Namespaces: []string{"a"}},
			{VendorID: "0529", ProductID: "0001", Namespaces: []string{"c", "a"}},
		}, []string{"a", "c"}},
		"everyone": {[]usbv1.DevicePolicy{
			{VendorID: "0529", Namespaces: []string{"a"}},
			{VendorID: "0529", Namespaces: []string{"*"}},
		}, []string{"*"}},
	} {
		if got := AllowedNamespaces(tc.policies, dongle); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", name, got, tc.want)
		}
	}
}

func TestSelects(t *testing.T) {
	dev := &usbv1.USBDevice{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-1-1-3"},
		Status:     usbv1.USBDeviceStatus{VendorID: "0529", ProductID: "0001", Serial: "A1", NodeName: "worker-1"},
	}
	for name, tc := range map[string]struct {
		sel  usbv1.DeviceSelector
		want bool
	}{
		"by name":         {usbv1.DeviceSelector{Name: "worker-1-1-3"}, true},
		"by another name": {usbv1.DeviceSelector{Name: "worker-2-1-3"}, false},
		"by vendor":       {usbv1.DeviceSelector{VendorID: "0529"}, true},
		"by model":        {usbv1.DeviceSelector{VendorID: "0529", ProductID: "0001"}, true},
		"another model":   {usbv1.DeviceSelector{VendorID: "0529", ProductID: "0002"}, false},
		"by serial":       {usbv1.DeviceSelector{VendorID: "0529", Serial: "A1"}, true},
		"another serial":  {usbv1.DeviceSelector{VendorID: "0529", Serial: "B2"}, false},
		"another node":    {usbv1.DeviceSelector{VendorID: "0529", NodeName: "worker-2"}, false},
	} {
		if got := selects(&tc.sel, dev); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}
