// Package usb reads the USB devices of a machine from sysfs.
package usb

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const classHub = 0x09

// Interface is one interface of the device's active configuration.
type Interface struct {
	Number   uint8
	Class    uint8
	SubClass uint8
	Protocol uint8
	Driver   string
}

// Device is a USB device as the node's sysfs describes it.
type Device struct {
	BusID         string // e.g. "1-3.2"
	BusNum        uint32
	DevNum        uint32
	SpeedMbps     string
	VendorID      uint16
	ProductID     uint16
	BcdDevice     uint16
	Class         uint8
	SubClass      uint8
	Protocol      uint8
	ConfigValue   uint8
	NumConfigs    uint8
	NumInterfaces uint8
	Manufacturer  string
	Product       string
	Serial        string
	Interfaces    []Interface
}

func readAttr(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func attrUint(dir, name string, base int) uint64 {
	v, _ := strconv.ParseUint(readAttr(dir, name), base, 32)
	return v
}

// ScanDevices lists the USB devices under sysRoot (normally "/sys"), without root hubs and
// hubs: those are not handed to guests.
func ScanDevices(sysRoot string) ([]Device, error) {
	base := filepath.Join(sysRoot, "bus/usb/devices")
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	var devs []Device
	for _, e := range entries {
		name := e.Name()
		// "usbN" are root hubs, "1-3:1.0" are interfaces.
		if strings.HasPrefix(name, "usb") || strings.Contains(name, ":") {
			continue
		}
		d, err := ReadDevice(sysRoot, name)
		if err != nil || d.Class == classHub {
			continue
		}
		devs = append(devs, *d)
	}
	sort.Slice(devs, func(i, j int) bool { return devs[i].BusID < devs[j].BusID })
	return devs, nil
}

// ReadDevice reads one device by bus ID.
func ReadDevice(sysRoot, busID string) (*Device, error) {
	if busID == "" || strings.ContainsAny(busID, "/:") || strings.HasPrefix(busID, ".") {
		return nil, fmt.Errorf("invalid bus ID %q", busID)
	}
	dir := filepath.Join(sysRoot, "bus/usb/devices", busID)
	if readAttr(dir, "idVendor") == "" {
		return nil, fmt.Errorf("no USB device %s", busID)
	}
	d := &Device{
		BusID:         busID,
		BusNum:        uint32(attrUint(dir, "busnum", 10)),
		DevNum:        uint32(attrUint(dir, "devnum", 10)),
		SpeedMbps:     readAttr(dir, "speed"),
		VendorID:      uint16(attrUint(dir, "idVendor", 16)),
		ProductID:     uint16(attrUint(dir, "idProduct", 16)),
		BcdDevice:     uint16(attrUint(dir, "bcdDevice", 16)),
		Class:         uint8(attrUint(dir, "bDeviceClass", 16)),
		SubClass:      uint8(attrUint(dir, "bDeviceSubClass", 16)),
		Protocol:      uint8(attrUint(dir, "bDeviceProtocol", 16)),
		ConfigValue:   uint8(attrUint(dir, "bConfigurationValue", 10)),
		NumConfigs:    uint8(attrUint(dir, "bNumConfigurations", 10)),
		NumInterfaces: uint8(attrUint(dir, "bNumInterfaces", 10)),
		Manufacturer:  readAttr(dir, "manufacturer"),
		Product:       readAttr(dir, "product"),
		Serial:        readAttr(dir, "serial"),
	}
	ifDirs, _ := filepath.Glob(filepath.Join(dir, busID+":*"))
	for _, ifDir := range ifDirs {
		itf := Interface{
			Number:   uint8(attrUint(ifDir, "bInterfaceNumber", 16)),
			Class:    uint8(attrUint(ifDir, "bInterfaceClass", 16)),
			SubClass: uint8(attrUint(ifDir, "bInterfaceSubClass", 16)),
			Protocol: uint8(attrUint(ifDir, "bInterfaceProtocol", 16)),
		}
		if l, err := os.Readlink(filepath.Join(ifDir, "driver")); err == nil {
			itf.Driver = filepath.Base(l)
		}
		d.Interfaces = append(d.Interfaces, itf)
	}
	sort.Slice(d.Interfaces, func(i, j int) bool { return d.Interfaces[i].Number < d.Interfaces[j].Number })
	return d, nil
}
