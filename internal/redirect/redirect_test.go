package redirect

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"k8s.io/client-go/rest"
)

// fakeTool stands in for usbredirect: it connects to the address after "--to", says which
// device it was given, and then repeats what it is sent until told to stop.
const fakeTool = `#!/bin/bash
[ "$1" = --device ] && [ "$3" = --to ] || { echo "bad arguments: $*" >&2; exit 2; }
exec 3<>"/dev/tcp/${4%:*}/${4#*:}"
echo "device $2" >&3
while read -r line <&3; do
  [ "$line" = quit ] && { echo "device gone" >&2; exit 1; }
  echo "echo $line" >&3
done
`

func TestRunCarriesTheStreamBothWays(t *testing.T) {
	tool := filepath.Join(t.TempDir(), "usbredirect")
	if err := os.WriteFile(tool, []byte(fakeTool), 0o755); err != nil {
		t.Fatal(err)
	}

	got := make(chan string, 4)
	var path, auth string
	upgrader := websocket.Upgrader{Subprotocols: []string{subprotocol}}
	// The VM's end: expects the tool's greeting, sends a line, expects it back, then makes
	// the tool exit.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		ws, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		for _, send := range []string{"ping\n", "quit\n", ""} {
			_, msg, err := ws.ReadMessage()
			if err != nil {
				return
			}
			got <- strings.TrimSpace(string(msg))
			if send != "" {
				_ = ws.WriteMessage(websocket.BinaryMessage, []byte(send))
			}
		}
	}))
	defer srv.Close()

	d, err := NewDialer(&rest.Config{Host: srv.URL, BearerToken: "secret", TLSClientConfig: rest.TLSClientConfig{Insecure: true}})
	if err != nil {
		t.Fatal(err)
	}
	d.Command = tool

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	connected := false
	err = d.Run(ctx, Target{Namespace: "ns", VMI: "vm", BusNum: 1, DevNum: 28}, func() { connected = true })

	if path != "/apis/subresources.kubevirt.io/v1/namespaces/ns/virtualmachineinstances/vm/usbredir" || auth != "Bearer secret" {
		t.Errorf("request: %q with %q", path, auth)
	}
	if !connected {
		t.Error("connected was not called")
	}
	for _, want := range []string{"device 1-28", "echo ping"} {
		select {
		case line := <-got:
			if line != want {
				t.Errorf("the VM got %q, want %q", line, want)
			}
		default:
			t.Errorf("the VM never got %q", want)
		}
	}
	// The tool's last words are the reason the redirection ended.
	if err == nil || !strings.Contains(err.Error(), "device gone") {
		t.Errorf("Run returned %v", err)
	}
}

func TestRunStopsWhenCancelled(t *testing.T) {
	tool := filepath.Join(t.TempDir(), "usbredirect")
	if err := os.WriteFile(tool, []byte(fakeTool), 0o755); err != nil {
		t.Fatal(err)
	}
	upgrader := websocket.Upgrader{Subprotocols: []string{subprotocol}}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ws, err := upgrader.Upgrade(w, r, nil); err == nil {
			defer ws.Close()
			for {
				if _, _, err := ws.ReadMessage(); err != nil {
					return
				}
			}
		}
	}))
	defer srv.Close()
	d, err := NewDialer(&rest.Config{Host: srv.URL, TLSClientConfig: rest.TLSClientConfig{Insecure: true}})
	if err != nil {
		t.Fatal(err)
	}
	d.Command = tool

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, Target{Namespace: "ns", VMI: "vm", BusNum: 1, DevNum: 2}, cancel) }()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Errorf("Run returned %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
}
