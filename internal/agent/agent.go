// Package agent runs on every selected node: it keeps the USBDevice inventory of its node up
// to date, and plugs the devices that a USBRedirection holds into that redirection's VM.
package agent

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	usbv1 "github.com/nr3v0/usbredir-operator/api/v1alpha1"
	"github.com/nr3v0/usbredir-operator/internal/redirect"
	"github.com/nr3v0/usbredir-operator/internal/usb"
)

type Options struct {
	NodeName string
	SysRoot  string
	// Interval is how often to look for plugged and unplugged devices.
	Interval time.Duration
	// Retry is how long to wait before plugging a device in again after it failed or ended.
	Retry time.Duration
}

// session is one device on its way into, or plugged into, a VM.
type session struct {
	redirection types.UID
	ref         usbv1.RedirectionRef // Since is zero until the device is plugged in
	devNum      uint32
	cancel      context.CancelFunc
	done        chan struct{}
}

type agent struct {
	Options
	log    *slog.Logger
	reader client.Reader // informer cache: redirections, and USBDevices
	client client.Client
	dialer *redirect.Dialer
	node   *corev1.Node

	mu       sync.Mutex
	sessions map[string]*session // by bus ID
	ended    map[string]ending   // by bus ID: how the last session went
}

type ending struct {
	at      time.Time
	message string
}

// DeviceName is the name of the USBDevice for a bus ID of a node, e.g. "worker-2-1-3.2".
func DeviceName(nodeName, busID string) string {
	short, _, _ := strings.Cut(nodeName, ".")
	return short + "-" + busID
}

func Run(ctx context.Context, o Options) error {
	scheme := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))
	utilruntime.Must(usbv1.AddToScheme(scheme))
	cfg := ctrl.GetConfigOrDie()

	a := &agent{Options: o, log: slog.Default(), sessions: map[string]*session{}, ended: map[string]ending{}}
	var err error
	if a.client, err = client.New(cfg, client.Options{Scheme: scheme}); err != nil {
		return err
	}
	if a.dialer, err = redirect.NewDialer(cfg); err != nil {
		return err
	}
	a.node = &corev1.Node{}
	if err := a.client.Get(ctx, client.ObjectKey{Name: o.NodeName}, a.node); err != nil {
		return fmt.Errorf("get node: %w", err)
	}

	c, err := cache.New(cfg, cache.Options{Scheme: scheme})
	if err != nil {
		return err
	}
	for _, obj := range []client.Object{&usbv1.USBRedirection{}, &usbv1.USBDevice{}} {
		if _, err := c.GetInformer(ctx, obj); err != nil {
			return err
		}
	}
	go func() { _ = c.Start(ctx) }()
	if !c.WaitForCacheSync(ctx) {
		return fmt.Errorf("cache did not sync")
	}
	a.reader = c
	a.log.Info("agent started", "node", o.NodeName)

	t := time.NewTicker(o.Interval)
	defer t.Stop()
	for {
		if err := a.sync(ctx); err != nil && ctx.Err() == nil {
			a.log.Error("sync failed", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			a.stopAll() // give the devices back to the node before the pod goes away
			return nil
		case <-t.C:
		}
	}
}

// wanted lists, by bus ID, the redirections that hold a device of this node and are ready
// for it.
func (a *agent) wanted(ctx context.Context) (map[string]*usbv1.USBRedirection, error) {
	var list usbv1.USBRedirectionList
	if err := a.reader.List(ctx, &list); err != nil {
		return nil, err
	}
	out := map[string]*usbv1.USBRedirection{}
	for i := range list.Items {
		r := &list.Items[i]
		if r.Status.NodeName != a.NodeName || r.Status.BusID == "" || r.DeletionTimestamp != nil ||
			(r.Status.Phase != usbv1.PhaseConnecting && r.Status.Phase != usbv1.PhaseAttached) {
			continue
		}
		out[r.Status.BusID] = r
	}
	return out, nil
}

// sync starts and stops redirections, and makes the USBDevice objects of this node match
// what is plugged in.
func (a *agent) sync(ctx context.Context) error {
	devs, err := usb.ScanDevices(a.SysRoot)
	if err != nil {
		return err
	}
	present := map[string]*usb.Device{}
	for i := range devs {
		present[devs[i].BusID] = &devs[i]
	}
	wanted, err := a.wanted(ctx)
	if err != nil {
		return err
	}

	a.mu.Lock()
	for busID, s := range a.sessions {
		r, d := wanted[busID], present[busID]
		// Not wanted any more, wanted by someone else, or unplugged (and maybe replaced).
		if r == nil || r.UID != s.redirection || d == nil || d.DevNum != s.devNum {
			s.cancel()
		}
	}
	for busID, r := range wanted {
		d := present[busID]
		if d == nil || a.sessions[busID] != nil || time.Since(a.ended[busID].at) < a.Retry {
			continue
		}
		a.start(ctx, r, d)
	}
	for busID := range a.ended {
		if wanted[busID] == nil {
			delete(a.ended, busID)
		}
	}
	state := map[string]usbv1.USBDeviceStatus{}
	for _, d := range devs {
		st := deviceStatus(a.NodeName, &d)
		if s := a.sessions[d.BusID]; s != nil && !s.ref.Since.IsZero() {
			ref := s.ref
			st.Redirection = &ref
		} else if wanted[d.BusID] != nil {
			st.Message = a.ended[d.BusID].message
		}
		state[DeviceName(a.NodeName, d.BusID)] = st
	}
	a.mu.Unlock()

	return a.publish(ctx, state)
}

// start plugs the device into the redirection's VM, in the background. Called with a.mu held.
func (a *agent) start(ctx context.Context, r *usbv1.USBRedirection, d *usb.Device) {
	ctx, cancel := context.WithCancel(ctx)
	s := &session{
		redirection: r.UID,
		ref:         usbv1.RedirectionRef{Namespace: r.Namespace, Name: r.Name, VMName: r.Spec.VMName},
		devNum:      d.DevNum,
		cancel:      cancel,
		done:        make(chan struct{}),
	}
	a.sessions[d.BusID] = s
	target := redirect.Target{Namespace: r.Namespace, VMI: r.Spec.VMName, BusNum: int(d.BusNum), DevNum: int(d.DevNum)}
	log := a.log.With("busID", d.BusID, "vm", r.Namespace+"/"+r.Spec.VMName)
	go func() {
		defer close(s.done)
		defer cancel()
		err := a.dialer.Run(ctx, target, func() {
			a.mu.Lock()
			s.ref.Since = metav1.NewTime(time.Now().Truncate(time.Second))
			a.mu.Unlock()
			log.Info("device plugged into the virtual machine")
		})
		a.mu.Lock()
		delete(a.sessions, d.BusID)
		e := ending{at: time.Now()}
		if ctx.Err() == nil { // not stopped by us: worth telling
			e.message = err.Error()
		}
		a.ended[d.BusID] = e
		a.mu.Unlock()
		log.Info("redirection ended", "reason", err.Error())
	}()
}

func (a *agent) stopAll() {
	a.mu.Lock()
	all := make([]*session, 0, len(a.sessions))
	for _, s := range a.sessions {
		s.cancel()
		all = append(all, s)
	}
	a.mu.Unlock()
	for _, s := range all {
		<-s.done
	}
}

func deviceStatus(nodeName string, d *usb.Device) usbv1.USBDeviceStatus {
	st := usbv1.USBDeviceStatus{
		NodeName:     nodeName,
		BusID:        d.BusID,
		BusNum:       int32(d.BusNum),
		DevNum:       int32(d.DevNum),
		VendorID:     fmt.Sprintf("%04x", d.VendorID),
		ProductID:    fmt.Sprintf("%04x", d.ProductID),
		Manufacturer: d.Manufacturer,
		Product:      d.Product,
		Serial:       d.Serial,
		DeviceClass:  fmt.Sprintf("%02x", d.Class),
		Speed:        d.SpeedMbps,
	}
	for _, i := range d.Interfaces {
		st.Interfaces = append(st.Interfaces, usbv1.USBInterface{
			Number: int32(i.Number), Class: fmt.Sprintf("%02x", i.Class),
			SubClass: fmt.Sprintf("%02x", i.SubClass), Protocol: fmt.Sprintf("%02x", i.Protocol),
			Driver: i.Driver,
		})
	}
	return st
}

// publish makes the USBDevice objects of this node match state.
func (a *agent) publish(ctx context.Context, want map[string]usbv1.USBDeviceStatus) error {
	var have usbv1.USBDeviceList
	if err := a.reader.List(ctx, &have, client.MatchingLabels{usbv1.LabelNode: a.NodeName}); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i := range have.Items {
		dev := &have.Items[i]
		st, ok := want[dev.Name]
		if !ok {
			if err := a.client.Delete(ctx, dev); err != nil && !apierrors.IsNotFound(err) {
				return err
			}
			a.log.Info("device unplugged", "device", dev.Name)
			continue
		}
		seen[dev.Name] = true
		if !statusEqual(&dev.Status, &st) {
			upd := dev.DeepCopy()
			upd.Status = st
			if err := a.client.Status().Update(ctx, upd); err != nil && !apierrors.IsConflict(err) {
				return err
			}
		}
	}
	for name, st := range want {
		if seen[name] {
			continue
		}
		dev := &usbv1.USBDevice{ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{usbv1.LabelNode: a.NodeName},
			// Gone with the node.
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "v1", Kind: "Node", Name: a.node.Name, UID: a.node.UID,
			}},
		}}
		if err := a.client.Create(ctx, dev); err != nil {
			if apierrors.IsAlreadyExists(err) {
				continue // the cache has not caught up; next round
			}
			return err
		}
		dev.Status = st
		if err := a.client.Status().Update(ctx, dev); err != nil {
			return err
		}
		a.log.Info("device found", "device", name, "id", st.VendorID+":"+st.ProductID, "product", st.Product)
	}
	return nil
}

// statusEqual compares two statuses; a metav1.Time that went through the API server differs
// from the original by its location only.
func statusEqual(a, b *usbv1.USBDeviceStatus) bool {
	x, y := *a, *b
	if x.Redirection != nil && y.Redirection != nil && x.Redirection.Since.Time.Equal(y.Redirection.Since.Time) {
		rx, ry := *x.Redirection, *y.Redirection
		rx.Since, ry.Since = metav1.Time{}, metav1.Time{}
		x.Redirection, y.Redirection = &rx, &ry
	}
	return reflect.DeepEqual(&x, &y)
}
