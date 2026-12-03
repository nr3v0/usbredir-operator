# Spike: USB redirection across a live migration without a replug

Date: 2026-12-01. Cluster: OpenShift 5.0 / KubeVirt 1.9, QEMU 10.1.0 (`qemu-kvm-core-10.1.0-17.el9_8.9`),
usbredir 0.13. VM: `usbip-test/usbip-guest` (Fedora, 2 GiB). Device: a USB 3.0 mass-storage
stick (`13fe:6700`) in `ocs-master-1`.

## Question

Today a live migration unplugs a redirected USB device from the guest and plugs it in again
(see *What happens when* in the [README](README.md)). A mounted file system goes stale, and
license software that checks its key sees it missing. Can the device stay plugged in?

## Answer

**Yes.** With the stream handed from the old QEMU to the new one at the right byte, the guest
sees nothing: same USB device number, same `/dev/sda`, the mount stays, reads in progress
complete with correct data, and the kernel log has no USB or SCSI line.

Nine of nine migrations under continuous read load were seamless once two bugs in the test
program were fixed. Before that, two runs failed badly, and how they failed matters:

**A handover that is wrong by even one chunk does not degrade to a replug. It hangs the
device or crashes QEMU and with it the VM.** See [Failures](#failures).

The mechanism needs things the operator does not do today and that KubeVirt does not offer
as an interface: direct access to the virt-launcher's private sockets on every node. See
[What a real implementation needs](#what-a-real-implementation-needs).

## Why it can work

From reading the sources (QEMU `hw/usb/redirect.c`, `chardev/char-socket.c`; usbredir
`usbredirparser.c`; spice `server/spicevmc.cpp`; KubeVirt `pkg/virt-handler/rest/console.go`,
`pkg/virt-api/rest/usbredir.go`):

- QEMU migrates the whole usb-redir session: the parser state including a half-received
  message and unsent output, and the list of requests still waiting for a reply.
- If the destination QEMU finds its redirection socket **already connected** when it loads
  that state, it carries on. If not, it logs `usb-redir connection broken during migration`
  and unplugs the device. That second path is what happens today.
- A destination QEMU started for an incoming migration listens on its `virt-usbredir-N`
  sockets from the start, and a connection made in that phase gets no new handshake.
- SPICE uses this: the client connects to the destination early and the SPICE server, which
  runs inside QEMU, passes the leftover data across.
- `usbredirect` does not have to change. It talks to a local bridge, and the bridge can swap
  the QEMU behind it.

Two things stand in the way with KubeVirt:

1. The `usbredir` API endpoint reaches the node the VM is on now, never the migration
   target. The target's socket has to be opened directly on its node.
2. Bytes sent to the source but not read when it stops are lost, and through the API there
   is no way to know how many. On the node, there is: see below.

## What was built

`hack/spike/main.go`, about 640 lines, not part of the operator. Run by hand in one
privileged pod per node (`hostPID`, the operator image for `usbredirect`).

```mermaid
flowchart LR
    stick[/"USB stick"/] <--> tool["usbredirect"]
    subgraph m1["Node with the stick"]
        tool <-->|"TCP 127.0.0.1"| hub["spike hub<br/>keeps a history of<br/>device-to-VM bytes"]
    end
    subgraph src["Source node"]
        r1["spike node relay<br/>counts bytes consumed"] <-->|"unix socket"| q1["QEMU (source)"]
    end
    subgraph dst["Target node"]
        r2["spike node relay"] <-->|"unix socket"| q2["QEMU (incoming)"]
    end
    hub <==>|"TCP"| r1
    hub <-.->|"TCP: connected early,<br/>silent until the switch"| r2
```

- **Node relay** (every node): finds the QEMU of a VM in `/proc`, and opens
  `/proc/<pid>/root/var/run/kubevirt-private/<vmi-uid>/virt-usbredir-<slot>`. It writes to
  QEMU one chunk of at most 4096 bytes at a time and sends the next only when the socket is
  empty again (`SIOCOUTQ` is 0). QEMU reads this socket 4096 bytes per call, so a chunk
  alone in the socket is read entirely or not at all. The relay therefore knows exactly how
  many bytes QEMU consumed.
- **Hub** (the device's node): runs `usbredirect`, keeps the device-to-VM bytes in a history
  buffer, and polls the other nodes for an incoming QEMU of the same VM. When one appears it
  connects and sends nothing.
- **The switch**: triggered by the first data from the target or by the source QEMU closing
  its socket. The hub stops sending, asks the source relay how much was consumed, forwards
  whatever the source QEMU still wrote, then sends the target everything from the consumed
  offset on, and continues there.

## Results

Guest-side evidence was taken on the VM's serial console: the USB device number in sysfs
(it goes up at every replug), `lsblk`, the mount, `dmesg`, and a loop that reads the same
16 MiB of the stick with `O_DIRECT` and prints its MD5.

| Run | Load | Result | Bytes replayed to the target |
| --- | --- | --- | --- |
| 1 | idle | Seamless. Device number 7 before and after, `/mnt/sda` still mounted. | 0 |
| 2 | idle | Seamless. | 0 |
| 3 | reads | **Failed.** Stream dead; guest in an endless `reset SuperSpeed USB device` loop. | 630,810, 4096 too few |
| 4 | reads | **Failed.** Target QEMU aborted 50 ms after the switch; the VM was restarted. | 290,842, 4096 too many |
| 5–13 | reads | **Seamless, 9 of 9.** | 147,482 to 1,048,602 |

Runs 5 to 13, one read loop running through all of them:

- 82 reads, 82 identical checksums.
- Device number 2 throughout; `sda1` mounted throughout; `special.key` readable with the
  same checksum after the last run.
- No kernel message about USB, SCSI or I/O after the initial attach.
- Longest time between two completed reads 3.2 s, against 2.3 s for an undisturbed one: the
  migration cost a read less than a second.
- The switch itself took under 1 ms in the hub once triggered. It was always triggered by
  the source QEMU closing its socket, about 0.5 s after KubeVirt reported the migration's
  end; a guest waiting for replies sends nothing new, so "first data from the target" never
  fired under load.

For comparison, the same stick through the operator as it is today: the migration earlier
that day left the guest with `Input/output error` on the mount until it was remounted.

## Failures

Both failed runs were bugs in the test relay's byte accounting, not flaws in the idea. They
are recorded because they show how narrow the margin is.

- **Run 3, 4096 bytes skipped.** When a QEMU exits, the kernel throws away what is unread in
  its socket, and the socket looks empty. The relay took that for "consumed". The target
  QEMU then missed 4096 bytes in the middle of a bulk transfer and the stream lost framing.
  Fix: after seeing an empty socket, check for hang-up before counting. The kernel marks
  the hang-up before discarding the data, so the order of the two checks is safe.
- **Run 4, 4096 bytes sent twice.** The hang-up check treated an interrupted `poll()`
  (`EINTR`) as a hang-up. The relay stopped writing ten seconds before the migration, and at
  the switch a chunk QEMU had already read was sent again. QEMU hit an assertion in
  `hw-usb-redirect.so` and dumped core (`systemd-coredump` on the target node, 07:37:52 UTC).
  KubeVirt reported `Migration failed because target pod shutdown during migration` and
  restarted the VM. Fix: retry on `EINTR`.

What follows from them:

- A corrupt usb-redir stream can abort QEMU. The spike did that by accident, as a privileged
  process on the socket; it is a robustness bug in QEMU that is worth reporting upstream.
- There is no safe "almost right". An implementation must either know the consumed offset
  exactly or give up and close the target connection before sending anything, which falls
  back to today's replug.

## Caveats and what was not tested

- **One device, one kind of traffic.** A mass-storage stick doing reads on an xHCI
  controller. Not tested: writes in flight, interrupt and isochronous endpoints, HID
  devices, a real license dongle, Windows guests, UAS.
- **Throughput.** Through the spike the stick read at about 7 MB/s; through the operator's
  normal path it reads at about 54 MB/s. The one-chunk-at-a-time writing is the likely
  cause (each 4 KiB waits for a poll loop with a sleep). It only needs to be exact while a
  migration is running, so normal operation could write freely, but that was not tried.
- **Only successful migrations.** A failed or cancelled migration was not tested. The code
  drops the target connection and stays on the source, by design, unproven.
- **Timing was never tight.** The target was connected 1.5 to 10 s before the switch. A
  migration that completes before the hub notices the target would end in today's replug,
  or worse if the hub connected late and then sent mid-stream data to a fresh session. A
  real implementation has to detect "too late" and not send.
- **The all-or-nothing rule depends on QEMU's read size** (`CHR_READ_BUF_LEN`, 4096). It is
  an implementation detail, not an interface, and could change.
- **Post-copy migration** was not considered; the cluster uses pre-copy.
- Nine runs is evidence, not proof. A rare race would not have shown.

## What a real implementation needs

1. **Agents on every node open launcher sockets directly**, in normal operation as well as
   during migration, instead of using KubeVirt's `usbredir` API. That takes `hostPID` and
   reaching into another pod's private directory, on top of the privileges the agent has.
   On this cluster SELinux did not object to a privileged container doing so.
2. **An agent-to-agent connection** between the device's node and the VM's nodes, with its
   own authentication and encryption. The spike used plain TCP between pods.
3. **Exact consumed-byte accounting** as in the spike, plus a refusal path: when in doubt,
   close and replug.
4. **Knowledge of migrations.** The spike polls `/proc` on every node five times a second.
   An agent would watch the VMI's `migrationState` for the target node and pod.
5. **Acceptance that it rests on KubeVirt and QEMU internals**: socket names and paths, the
   chardev read size, the no-handshake behaviour of an incoming QEMU. None is a supported
   interface, and a mistake costs a VM crash rather than a replug.

The cleaner home for this is KubeVirt itself. `virt-handler` runs on both nodes of a
migration, already owns these sockets and already has a channel between source and target.
A proposal there, with this spike as evidence, is the route that could become supported.

## Recommendation

Not decided here. The options, in order of effort:

- **Stay with the replug** and the guest-side automount from the README. Zero risk, and
  software that checks the device sees it missing for seconds.
- **Build it into the operator as an opt-in mode** for VMs whose software cannot tolerate
  the gap. Before that: test with the real dongle, a failed migration, and many more
  migrations in a loop to look for rare races.
- **Take it upstream to KubeVirt.** Slower, and the only path to something supported.

## Reproducing

    CGO_ENABLED=0 go build -o spike ./hack/spike
    # one privileged pod per node (hostPID, /dev/bus/usb, image with usbredirect); in each:
    spike node --listen :7700
    # in the pod on the device's node, with the operator's USBRedirection for it removed:
    spike hub --device BUS-DEV --domain NAMESPACE_VMNAME --slot 0 --nodes ip:7700,ip:7700,...
    # then create a VirtualMachineInstanceMigration and watch the hub's log

## Side effects of the spike on the test cluster

- `usbip-guest` was **rebooted once** by the QEMU crash in run 4.
- The stick was pulled from the guest several times while mounted read-write, and exFAT now
  reports `Volume was not properly unmounted`. Nothing was written to it by the tests, but
  an `fsck.exfat` is advisable.
- The operator's `USBRedirection` for the stick was removed for the test and recreated
  afterwards with the same spec; it is `Attached` again. The spike pods are deleted.
