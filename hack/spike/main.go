// spike: can a USB redirection survive a live migration without the guest seeing a replug?
//
// Not part of the operator. A manual experiment, run by hand in privileged pods:
//
//	spike node  --listen :7700
//	    On every node. Gives the hub the usb-redir socket of a QEMU on this node, straight
//	    from the virt-launcher's private directory (not through KubeVirt's API), and counts
//	    exactly how many bytes that QEMU has consumed.
//	spike hub   --device BUS-DEV --domain NS_VM --nodes ip:7700,ip:7700,...
//	    On the node with the USB device. Runs usbredirect, connects it to the QEMU of the VM,
//	    and when a migration target QEMU appears on another node, connects to that too and
//	    moves the stream over at the moment the source stops.
//
// Wire format between hub and node: 1 byte type, 4 bytes big-endian length, payload.
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	tConnect = 'C' // hub->node: "domain slot"
	tProbe   = 'P' // hub->node: "domain"; answered with tReply and closed
	tData    = 'D' // both ways: usbredir bytes
	tQuery   = 'Q' // hub->node: how much did QEMU consume? no more data follows
	tReply   = 'R' // node->hub: JSON
	tEOF     = 'F' // node->hub: QEMU closed its socket
	tError   = 'E' // node->hub: text

	// QEMU reads its chardev socket 4096 bytes at a time (CHR_READ_BUF_LEN). A chunk of at
	// most that size, alone in the socket, is consumed entirely or not at all.
	chunk = 4096
)

type frameConn struct {
	c  net.Conn
	r  *bufio.Reader
	mu sync.Mutex
}

func newFrameConn(c net.Conn) *frameConn { return &frameConn{c: c, r: bufio.NewReaderSize(c, 1<<16)} }

func (f *frameConn) send(t byte, p []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	h := [5]byte{t}
	binary.BigEndian.PutUint32(h[1:], uint32(len(p)))
	if _, err := f.c.Write(h[:]); err != nil {
		return err
	}
	_, err := f.c.Write(p)
	return err
}

func (f *frameConn) recv() (byte, []byte, error) {
	var h [5]byte
	if _, err := io.ReadFull(f.r, h[:]); err != nil {
		return 0, nil, err
	}
	p := make([]byte, binary.BigEndian.Uint32(h[1:]))
	_, err := io.ReadFull(f.r, p)
	return h[0], p, err
}

// ---------------------------------------------------------------------------------------------
// node
// ---------------------------------------------------------------------------------------------

type qemuProc struct {
	PID      int  `json:"pid"`
	Incoming bool `json:"incoming"`
}

// findQEMU lists the QEMU processes of a libvirt domain on this node (needs hostPID).
func findQEMU(domain string) []qemuProc {
	var out []qemuProc
	dirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, d := range dirs {
		b, err := os.ReadFile(d + "/cmdline")
		if err != nil || len(b) == 0 {
			continue
		}
		args := strings.Split(string(b), "\x00")
		if !strings.Contains(args[0], "qemu") {
			continue
		}
		match, incoming := false, false
		for _, a := range args {
			if strings.HasPrefix(a, "guest="+domain+",") || a == "guest="+domain {
				match = true
			}
			if a == "-incoming" {
				incoming = true
			}
		}
		if match {
			pid, _ := strconv.Atoi(filepath.Base(d))
			out = append(out, qemuProc{PID: pid, Incoming: incoming})
		}
	}
	return out
}

type reply struct {
	QEMU []qemuProc `json:"qemu,omitempty"`
	// Bytes of the hub's stream on this connection that QEMU has consumed for certain.
	Consumed int64 `json:"consumed"`
	// Bytes received from the hub in total.
	Received int64 `json:"received"`
	// Bytes written to QEMU's socket and still unread there (one chunk at most).
	Outstanding int  `json:"outstanding"`
	OutQ        int  `json:"outq"`
	EOF         bool `json:"eof"`
}

func outq(c *net.UnixConn) int {
	rc, err := c.SyscallConn()
	if err != nil {
		return -1
	}
	n := -1
	_ = rc.Control(func(fd uintptr) { n, _ = unix.IoctlGetInt(int(fd), unix.SIOCOUTQ) })
	return n
}

// hungUp reports whether the peer of the socket has closed it.
func hungUp(c *net.UnixConn) bool {
	rc, err := c.SyscallConn()
	if err != nil {
		return true
	}
	hup := true
	_ = rc.Control(func(fd uintptr) {
		for {
			fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLRDHUP}}
			_, err := unix.Poll(fds, 0)
			if err == unix.EINTR {
				continue // a signal, not an answer: asking again is the only safe thing
			}
			if err == nil {
				hup = fds[0].Revents&(unix.POLLHUP|unix.POLLRDHUP|unix.POLLERR) != 0
			}
			return
		}
	})
	return hup
}

func runNode(listen string) error {
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	log.Printf("node relay listening on %s", listen)
	for {
		c, err := l.Accept()
		if err != nil {
			return err
		}
		go serveNode(newFrameConn(c))
	}
}

func serveNode(f *frameConn) {
	defer f.c.Close()
	t, p, err := f.recv()
	if err != nil {
		return
	}
	if t == tProbe {
		b, _ := json.Marshal(reply{QEMU: findQEMU(string(p))})
		_ = f.send(tReply, b)
		return
	}
	if t != tConnect {
		return
	}
	var domain string
	var slot, pid int
	if _, err := fmt.Sscanf(string(p), "%s %d %d", &domain, &slot, &pid); err != nil {
		_ = f.send(tError, []byte("bad connect"))
		return
	}
	paths, _ := filepath.Glob(fmt.Sprintf("/proc/%d/root/var/run/kubevirt-private/*/virt-usbredir-%d", pid, slot))
	if len(paths) != 1 {
		_ = f.send(tError, []byte(fmt.Sprintf("usbredir socket of pid %d: found %d", pid, len(paths))))
		return
	}
	uc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: paths[0], Net: "unix"})
	if err != nil {
		_ = f.send(tError, []byte(err.Error()))
		return
	}
	defer uc.Close()
	log.Printf("connected to %s", paths[0])
	_ = f.send(tReply, []byte("{}"))

	var mu sync.Mutex
	var st reply
	lastRead := time.Now()
	done := make(chan struct{})

	// QEMU -> hub
	go func() {
		buf := make([]byte, 1<<16)
		for {
			n, err := uc.Read(buf)
			if n > 0 {
				mu.Lock()
				lastRead = time.Now()
				mu.Unlock()
				if f.send(tData, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				mu.Lock()
				st.EOF = true
				mu.Unlock()
				log.Printf("QEMU closed the socket: %v", err)
				_ = f.send(tEOF, nil)
				return
			}
		}
	}()

	// hub -> QEMU, one chunk at a time: the next one only after QEMU took the previous.
	in := make(chan []byte, 64)
	go func() {
		for p := range in {
			for len(p) > 0 {
				n := min(len(p), chunk)
				mu.Lock()
				st.Outstanding = n
				mu.Unlock()
				if _, err := uc.Write(p[:n]); err != nil {
					log.Printf("write to QEMU: %v", err)
					return
				}
				for outq(uc) > 0 {
					select {
					case <-done:
						return
					default:
						time.Sleep(20 * time.Microsecond)
					}
				}
				// An empty socket means QEMU read the chunk, unless QEMU went away: closing
				// a socket empties it too. The kernel marks the hang-up before it throws the
				// unread data away, so checking in this order cannot miss it. A QEMU that
				// has stopped for a migration reads nothing more before it exits.
				if hungUp(uc) {
					log.Printf("QEMU went away with %d bytes unread in its socket", n)
					return
				}
				mu.Lock()
				st.Consumed += int64(n)
				st.Outstanding = 0
				mu.Unlock()
				p = p[n:]
			}
		}
	}()
	defer close(done)

	for {
		t, p, err := f.recv()
		if err != nil {
			log.Printf("hub went away: %v", err)
			return
		}
		switch t {
		case tData:
			mu.Lock()
			st.Received += int64(len(p))
			mu.Unlock()
			in <- p
		case tQuery:
			// Everything QEMU wrote before it stopped must be on its way to the hub before
			// the answer: wait until its socket has been silent for a moment.
			for {
				mu.Lock()
				quiet, eof := time.Since(lastRead), st.EOF
				mu.Unlock()
				if eof || quiet > 300*time.Millisecond {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			mu.Lock()
			r := st
			mu.Unlock()
			r.OutQ = outq(uc)
			b, _ := json.Marshal(r)
			log.Printf("query: %s", b)
			_ = f.send(tReply, b)
		}
	}
}

// ---------------------------------------------------------------------------------------------
// hub
// ---------------------------------------------------------------------------------------------

type upstream struct {
	node string
	pid  int
	f    *frameConn
	// offset of the device->VM stream at which this connection started
	base int64
}

type hub struct {
	domain string
	slot   int
	nodes  []string
	tool   net.Conn

	mu      sync.Mutex
	cond    *sync.Cond
	history []byte // device->VM bytes from histOff on
	histOff int64
	total   int64 // device->VM bytes read from usbredirect
	sent    int64 // ... of which sent to cur
	cur     *upstream
	paused  bool
	old     map[string]bool // "node/pid" of QEMUs we have left
}

func dialNode(addr string) (*frameConn, error) {
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return nil, err
	}
	return newFrameConn(c), nil
}

func probe(addr, domain string) []qemuProc {
	f, err := dialNode(addr)
	if err != nil {
		return nil
	}
	defer f.c.Close()
	_ = f.c.SetDeadline(time.Now().Add(3 * time.Second))
	if f.send(tProbe, []byte(domain)) != nil {
		return nil
	}
	_, p, err := f.recv()
	if err != nil {
		return nil
	}
	var r reply
	_ = json.Unmarshal(p, &r)
	return r.QEMU
}

func (h *hub) connect(addr string, pid int) (*upstream, error) {
	f, err := dialNode(addr)
	if err != nil {
		return nil, err
	}
	if err := f.send(tConnect, []byte(fmt.Sprintf("%s %d %d", h.domain, h.slot, pid))); err != nil {
		f.c.Close()
		return nil, err
	}
	t, p, err := f.recv()
	if err != nil || t != tReply {
		f.c.Close()
		return nil, fmt.Errorf("connect to %s pid %d: %s %v", addr, pid, p, err)
	}
	return &upstream{node: addr, pid: pid, f: f}, nil
}

// sender carries the device->VM bytes to the current QEMU.
func (h *hub) sender() {
	for {
		h.mu.Lock()
		for h.paused || h.sent >= h.total {
			h.cond.Wait()
		}
		from := h.sent - h.histOff
		p := append([]byte(nil), h.history[from:]...)
		up := h.cur
		h.sent = h.total
		h.mu.Unlock()
		for len(p) > 0 {
			n := min(len(p), 1<<15)
			if err := up.f.send(tData, p[:n]); err != nil {
				log.Printf("send to %s: %v", up.node, err)
				break
			}
			p = p[n:]
		}
	}
}

// fromTool reads the device->VM bytes from usbredirect into the history.
func (h *hub) fromTool() error {
	buf := make([]byte, 1<<16)
	for {
		n, err := h.tool.Read(buf)
		if n > 0 {
			h.mu.Lock()
			h.history = append(h.history, buf[:n]...)
			h.total += int64(n)
			// Keep what a QEMU may not have consumed yet, and then some.
			if len(h.history) > 64<<20 {
				drop := len(h.history) - 32<<20
				h.history = append([]byte(nil), h.history[drop:]...)
				h.histOff += int64(drop)
			}
			h.cond.Broadcast()
			h.mu.Unlock()
		}
		if err != nil {
			return fmt.Errorf("usbredirect closed its connection: %w", err)
		}
	}
}

type event struct {
	up  *upstream
	t   byte
	p   []byte
	err error
}

func (h *hub) reader(up *upstream, ch chan<- event) {
	for {
		t, p, err := up.f.recv()
		ch <- event{up, t, p, err}
		if err != nil {
			return
		}
	}
}

func (h *hub) run() error {
	// Where is the VM now?
	var src *upstream
	for _, n := range h.nodes {
		for _, q := range probe(n, h.domain) {
			up, err := h.connect(n, q.PID)
			if err != nil {
				return err
			}
			src = up
		}
	}
	if src == nil {
		return errors.New("no QEMU of that domain on any node")
	}
	log.Printf("VM is on %s (pid %d); redirecting", src.node, src.pid)
	h.cur = src
	go h.sender()
	toolErr := make(chan error, 1)
	go func() { toolErr <- h.fromTool() }()

	srcEv := make(chan event, 256)
	go h.reader(src, srcEv)
	var dst *upstream
	var dstEv chan event
	var dstHeld [][]byte // VM->device bytes of the target, held until the source is drained
	switching := false
	var switchStart time.Time
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()

	startSwitch := func(why string) {
		if switching || dst == nil {
			return
		}
		switching, switchStart = true, time.Now()
		h.mu.Lock()
		h.paused = true
		h.mu.Unlock()
		log.Printf("SWITCH begins (%s): asking the source how much it consumed", why)
		if err := src.f.send(tQuery, nil); err != nil {
			log.Printf("query: %v", err)
		}
	}

	for {
		select {
		case err := <-toolErr:
			return err

		case <-tick.C:
			if dst != nil {
				continue
			}
			for _, n := range h.nodes {
				for _, q := range probe(n, h.domain) {
					key := fmt.Sprintf("%s/%d", n, q.PID)
					if (n == src.node && q.PID == src.pid) || h.old[key] || !q.Incoming {
						continue
					}
					up, err := h.connect(n, q.PID)
					if err != nil {
						log.Printf("target: %v", err)
						continue
					}
					log.Printf("migration target QEMU on %s (pid %d): connected, sending nothing yet", n, q.PID)
					dst, dstEv = up, make(chan event, 256)
					dstHeld = nil
					go h.reader(dst, dstEv)
				}
			}

		case e := <-dstEv:
			if e.up != dst {
				continue
			}
			switch {
			case e.err != nil || e.t == tEOF:
				if !switching {
					log.Printf("target went away before the switch (migration failed or was cancelled)")
					h.old[fmt.Sprintf("%s/%d", dst.node, dst.pid)] = true
					dst.f.c.Close()
					dst, dstEv = nil, nil
				} else {
					return errors.New("target QEMU closed the connection during the switch")
				}
			case e.t == tData:
				dstHeld = append(dstHeld, e.p)
				startSwitch("first data from the target")
			}

		case e := <-srcEv:
			if e.up != src {
				continue
			}
			switch {
			case e.err != nil:
				return fmt.Errorf("lost the node relay of the source: %w", e.err)
			case e.t == tData:
				if _, err := h.tool.Write(e.p); err != nil {
					return err
				}
			case e.t == tEOF:
				if dst == nil {
					return errors.New("QEMU closed the connection and there is no migration target")
				}
				startSwitch("source QEMU closed its socket")
			case e.t == tReply && switching:
				var r reply
				_ = json.Unmarshal(e.p, &r)
				h.mu.Lock()
				consumed := src.base + r.Consumed
				log.Printf("source consumed %d of %d bytes sent to it (%d never read, %d of them in its socket)",
					r.Consumed, h.sent-src.base, h.sent-consumed, r.Outstanding)
				if consumed < h.histOff {
					h.mu.Unlock()
					return errors.New("history too short for the replay")
				}
				h.old[fmt.Sprintf("%s/%d", src.node, src.pid)] = true
				src.f.c.Close()
				dst.base = consumed
				src, srcEv = dst, dstEv
				dst, dstEv = nil, nil
				h.cur, h.sent, h.paused = src, consumed, false
				h.cond.Broadcast()
				h.mu.Unlock()
				for _, p := range dstHeld {
					if _, err := h.tool.Write(p); err != nil {
						return err
					}
				}
				dstHeld, switching = nil, false
				log.Printf("SWITCH done in %s: stream continues on %s (pid %d)",
					time.Since(switchStart).Round(time.Millisecond), src.node, src.pid)
			}
		}
	}
}

func runHub(device, domain string, slot int, nodes []string) error {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	cmd := exec.Command("usbredirect", "--device", device, "--to", l.Addr().String())
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
	}()
	_ = l.(*net.TCPListener).SetDeadline(time.Now().Add(20 * time.Second))
	tool, err := l.Accept()
	if err != nil {
		return fmt.Errorf("usbredirect did not connect: %w", err)
	}
	h := &hub{domain: domain, slot: slot, nodes: nodes, tool: tool, old: map[string]bool{}}
	h.cond = sync.NewCond(&h.mu)
	return h.run()
}

func main() {
	log.SetFlags(log.Ltime | log.Lmicroseconds)
	if len(os.Args) < 2 {
		log.Fatal("usage: spike node|hub ...")
	}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	listen := fs.String("listen", ":7700", "node: address to listen on")
	device := fs.String("device", "", "hub: BUS-DEV of the USB device")
	domain := fs.String("domain", "", "hub: libvirt domain, NAMESPACE_VMNAME")
	slot := fs.Int("slot", 0, "hub: usb-redir slot of the VM")
	nodes := fs.String("nodes", "", "hub: node relays, comma separated host:port")
	_ = fs.Parse(os.Args[2:])
	var err error
	switch os.Args[1] {
	case "node":
		err = runNode(*listen)
	case "hub":
		err = runHub(*device, *domain, *slot, strings.Split(*nodes, ","))
	default:
		err = errors.New("unknown mode")
	}
	if err != nil {
		log.Fatal(err)
	}
}
