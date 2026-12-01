// Package redirect hands a USB device of this machine to a KubeVirt virtual machine.
//
// KubeVirt gives a VM with "clientPassthrough" a few USB redirection slots (QEMU usb-redir
// devices) and exposes them as the "usbredir" subresource of the VMI: a websocket carrying the
// usbredir protocol. On our end the usbredirect tool of the usbredir project speaks that
// protocol and drives the device through libusb. Run connects the two; it is what
// "virtctl usbredir" does on a workstation, here done next to the device.
//
// The guest sees the device on its emulated USB controller and needs no software for it.
package redirect

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"k8s.io/client-go/rest"
)

// subprotocol is the one KubeVirt's stream subresources speak: raw bytes in binary messages.
const subprotocol = "plain.kubevirt.io"

// Target is a redirection: which device to which virtual machine instance.
type Target struct {
	Namespace string
	VMI       string
	BusNum    int
	DevNum    int
}

// Dialer opens usbredir streams to virtual machine instances.
type Dialer struct {
	host      string
	tls       *tls.Config
	token     string
	tokenFile string
	// Command is the usbredirect binary.
	Command string
}

func NewDialer(cfg *rest.Config) (*Dialer, error) {
	tlsCfg, err := rest.TLSConfigFor(cfg)
	if err != nil {
		return nil, err
	}
	return &Dialer{host: cfg.Host, tls: tlsCfg, token: cfg.BearerToken, tokenFile: cfg.BearerTokenFile, Command: "usbredirect"}, nil
}

func (d *Dialer) dial(ctx context.Context, t Target) (*websocket.Conn, error) {
	u, err := url.Parse(d.host)
	if err != nil {
		return nil, err
	}
	u.Scheme = "wss"
	u.Path = fmt.Sprintf("/apis/subresources.kubevirt.io/v1/namespaces/%s/virtualmachineinstances/%s/usbredir", t.Namespace, t.VMI)
	header := http.Header{}
	token := d.token
	if d.tokenFile != "" { // service account tokens are rotated: read it every time
		if b, err := os.ReadFile(d.tokenFile); err == nil {
			token = strings.TrimSpace(string(b))
		}
	}
	if token != "" {
		header.Set("Authorization", "Bearer "+token)
	}
	dialer := websocket.Dialer{
		TLSClientConfig:  d.tls,
		Subprotocols:     []string{subprotocol},
		HandshakeTimeout: 20 * time.Second,
	}
	ws, resp, err := dialer.DialContext(ctx, u.String(), header)
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(body)))
		}
		return nil, err
	}
	return ws, nil
}

// Run redirects the device until ctx is cancelled, the VM goes away or the device is
// unplugged. connected is called once the stream to the VM is up and usbredirect has it.
// The error says why the redirection ended; it is never nil.
func (d *Dialer) Run(ctx context.Context, t Target, connected func()) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ws, err := d.dial(ctx, t)
	if err != nil {
		return fmt.Errorf("connecting to the virtual machine: %w", err)
	}
	defer ws.Close()

	// usbredirect connects to us; we carry its bytes to the VM and back.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer l.Close()

	var stderr strings.Builder
	cmd := exec.CommandContext(ctx, d.Command,
		"--device", fmt.Sprintf("%d-%d", t.BusNum, t.DevNum),
		"--to", l.Addr().String())
	cmd.Stderr = &stderr
	cmd.WaitDelay = 5 * time.Second
	// Asked nicely, usbredirect gives the device back to the node's drivers before it exits.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s: %w", d.Command, err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	toolErr := func(err error) error {
		msg := strings.TrimSpace(stderr.String())
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		if msg == "" && err != nil {
			msg = err.Error()
		}
		return fmt.Errorf("%s ended: %s", d.Command, msg)
	}

	accepted := make(chan net.Conn, 1)
	go func() {
		if c, err := l.Accept(); err == nil {
			accepted <- c
		}
	}()
	var conn net.Conn
	select {
	case conn = <-accepted:
	case err := <-exited:
		return toolErr(err)
	case <-time.After(20 * time.Second):
		cancel()
		<-exited
		return fmt.Errorf("%s did not connect", d.Command)
	}
	defer conn.Close()
	if connected != nil {
		connected()
	}

	// Either direction ending ends the redirection.
	var once sync.Once
	ended := make(chan error, 2)
	finish := func(err error) { once.Do(func() { ended <- err }) }
	go func() { // VM -> device
		for {
			typ, r, err := ws.NextReader()
			if err != nil {
				finish(fmt.Errorf("the virtual machine closed the connection: %w", err))
				return
			}
			if typ != websocket.BinaryMessage {
				continue
			}
			if _, err := io.Copy(conn, r); err != nil {
				finish(err)
				return
			}
		}
	}()
	go func() { // device -> VM
		buf := make([]byte, 64<<10)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				if werr := ws.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
					finish(fmt.Errorf("the virtual machine closed the connection: %w", werr))
					return
				}
			}
			if err != nil {
				finish(nil) // usbredirect went away; its exit says why
				return
			}
		}
	}()
	// The API server drops idle connections; a license key can be silent for a long time.
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				_ = ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
			}
		}
	}()

	select {
	case <-ctx.Done():
		cancel()
		<-exited
		return ctx.Err()
	case err := <-exited:
		return toolErr(err)
	case err := <-ended:
		cancel()
		xerr := <-exited
		if err == nil {
			return toolErr(xerr)
		}
		return err
	}
}
