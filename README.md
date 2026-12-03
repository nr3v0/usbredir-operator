# usbredir-operator

Plugs a USB device that sits in one of the cluster's nodes into a KubeVirt virtual machine on
OpenShift. Made for hardware license keys: the stick stays in its node, the VM runs on any
node and live migrates, and the guest sees an ordinary USB device on its USB controller.
Nothing is installed in the guest and nothing is changed on the nodes: no kernel arguments,
no kernel modules, no MachineConfig.

> **Status: experimental.** Built and tested on one cluster with one kind of device. Read
> [Limits](#limits) and [TODO.md](TODO.md) before relying on it.

- [How it works](#how-it-works)
- [Data flow and connectivity](#data-flow-and-connectivity)
- [Components](#components)
- [API reference](#api-reference)
- [Security model](#security-model)
- [Requirements](#requirements)
- [Install](#install)
- [Use](#use)
- [What happens when](#what-happens-when)
- [USB storage in the guest](#usb-storage-in-the-guest)
- [Troubleshooting](#troubleshooting)
- [Limits](#limits)
- [Development](#development)
- [Attribution](#attribution)
- [License](#license)

## How it works

KubeVirt gives a VM that has `spec.template.spec.domain.devices.clientPassthrough: {}` four
USB redirection slots (QEMU `usb-redir` devices) and exposes them as the `usbredir`
subresource of the running VM. It is what `virtctl usbredir` uses to share a USB device of a
workstation with a VM.

This operator does the same thing from inside the cluster. An agent runs on every node. The
agent on the node the device is plugged into runs the `usbredirect` tool (libusb, user space)
against the device and carries its stream to the VM through that subresource. The operator
decides which device goes to which VM, from `USBRedirection` objects and the cluster admin's
device policies.

Two things this is not, and why:

- **Not USB/IP.** That needs a kernel driver on both ends: `usbip-host` on the node and
  `vhci-hcd` in the guest (or on the VM's node). RHEL CoreOS ships neither module, and nodes
  with Secure Boot refuse self-built ones. An earlier version of this project served USB/IP
  from user space on the node; it worked, but every guest needed the USB/IP client. The
  directory and repository history may still carry the `usbip` name for that reason.
- **Not KubeVirt's host device passthrough.** That hands a device to a VM on the same node
  only, which ties the VM to the node with the stick and blocks live migration.

## Data flow and connectivity

Thick arrows are the USB traffic. Dashed arrows are the control plane: who reads and writes
which object.

```mermaid
flowchart LR
    admin(["Cluster admin"])
    owner(["VM owner"])

    subgraph cp["Control plane"]
        api["kube-apiserver"]
        virtapi["virt-api<br/>(aggregated API)"]
    end

    subgraph opns["Namespace usbredir-operator"]
        op["usbredir-operator<br/>(manager)"]
        plugin["usbredir-plugin<br/>(console plugin, nginx)"]
    end

    subgraph nodeA["Node A: has the stick"]
        stick[/"USB license key"/]
        subgraph agentpod["usbredir-agent pod (privileged)"]
            tool["usbredirect<br/>(libusb)"]
            agent["agent"]
        end
    end

    subgraph nodeB["Node B: runs the VM"]
        handler["virt-handler"]
        subgraph launcher["virt-launcher pod"]
            qemu["QEMU usb-redir slot"]
            guest["Guest OS<br/>plain USB device"]
        end
    end

    stick <==>|"/dev/bus/usb"| tool
    tool <==>|"TCP 127.0.0.1"| agent
    agent <==>|"WebSocket over TLS:<br/>VMI subresource usbredir"| api
    api <==> virtapi
    virtapi <==> handler
    handler <==>|"unix socket"| qemu
    qemu <==>|"emulated xHCI"| guest

    admin -.->|"USBRedirConfig:<br/>agents, device policies"| api
    owner -.->|"USBRedirection<br/>(console tab or oc)"| api
    op -.->|"watch all three kinds and VMIs;<br/>write DaemonSet and status"| api
    agent -.->|"write USBDevice inventory;<br/>watch USBRedirection"| api
    plugin -.->|"served to the browser<br/>by the console"| owner
```

The stream never leaves the cluster's own channels: the agent talks only to the API server,
with its service account token, and KubeVirt carries the bytes on to QEMU the same way it
carries VNC and serial consoles. No NodePort, no Service and no extra network is involved, so
the VM and the stick can be on different nodes, and the VM does not need a network path to
the node.

### Attaching a device, step by step

```mermaid
sequenceDiagram
    autonumber
    actor Owner as VM owner
    participant API as kube-apiserver
    participant Op as usbredir-operator
    participant Agent as usbredir-agent (node A)
    participant KV as virt-api / virt-handler
    participant VM as QEMU and guest (node B)

    Agent->>API: USBDevice for every stick found in sysfs (every 3 s)
    Owner->>API: create USBRedirection (vmName, device selector)
    API-->>Op: watch event
    Op->>API: read USBRedirConfig, USBDevices, VMI
    Note over Op: selector matches a device,<br/>policy allows the namespace,<br/>nobody else holds it,<br/>VMI is Running with clientPassthrough
    Op->>API: status: Connecting, deviceName, nodeName, busID
    API-->>Agent: watch event
    Agent->>API: open WebSocket .../virtualmachineinstances/NAME/usbredir
    API->>KV: proxy the stream
    KV->>VM: connect to a free usb-redir slot
    Agent->>Agent: start usbredirect --device BUS-DEV, bridge it to the WebSocket
    Note over Agent: the node's own driver (e.g. usbhid) lets go of the device
    VM-->>VM: guest sees a USB hotplug
    Agent->>API: USBDevice.status.redirection = this redirection
    API-->>Op: watch event
    Op->>API: status: Attached
```

### Phases of a `USBRedirection`

```mermaid
stateDiagram-v2
    [*] --> Pending
    Pending --> Connecting: device found, allowed and free, VM running with clientPassthrough
    Connecting --> Attached: agent reports the device plugged in
    Attached --> Connecting: stream ended (live migration, agent restart, replug)
    Connecting --> Pending: VM stopped, device gone or access revoked
    Attached --> Pending: VM stopped, device gone or access revoked
    Attached --> [*]: redirection deleted, device goes back to the node
```

`Pending` always comes with a message saying what is missing.

## Components

Everything runs in the namespace `usbredir-operator`.

| Component | Kind | What it does |
| --- | --- | --- |
| `usbredir-operator` | Deployment, 1 replica, leader election | Creates the agent DaemonSet from `USBRedirConfig`. Resolves every `USBRedirection` to one device and writes the result to its status. Unprivileged. |
| `usbredir-agent` | DaemonSet, created by the operator | Scans the node's sysfs every 3 s and keeps the `USBDevice` objects of its node current. Plugs the devices that a `USBRedirection` holds into that VM. Privileged, with `/dev/bus/usb` of the host. |
| `usbredir-plugin` | Deployment, 2 replicas, plus `ConsolePlugin` | Static files of the console plugin, served by nginx. |

The operator and the agent are one binary, `usbredir-operator`, with three subcommands:
`manager`, `agent` and `redirect` (plug one device into one VM by hand, for debugging). The
agents run whatever image the manager runs; the manager reads it from its own pod.

The agent does not act on `USBRedirection.spec`. It acts on the status the operator wrote
(`nodeName`, `busID`, phase `Connecting` or `Attached`), so every decision about who gets
which device is made in one place.

## API reference

API group `usbredir.openshift.works/v1alpha1`.

| Kind | Scope | Who writes it | What it is |
| --- | --- | --- | --- |
| `USBRedirConfig` (named `cluster`) | cluster | cluster admin | Which nodes run the agent, and which namespaces may use which devices. Without it nothing runs. |
| `USBDevice` | cluster | the agents | Inventory: one per USB device plugged into a node (hubs left out), and the VM it is plugged into. |
| `USBRedirection` (short name `usbredir`) | namespace | VM owner | "This VM gets that device." |

### USBRedirConfig

Only the object named `cluster` is accepted.

| Field | Meaning |
| --- | --- |
| `spec.nodeSelector` | Nodes that run the agent. Empty: every node. |
| `spec.tolerations` | Tolerations of the agent pods. Default: every taint, so control plane nodes are included. |
| `spec.devicePolicies[]` | Which namespaces may attach which devices. A device no policy matches cannot be attached by anyone. |
| `…devicePolicies[].vendorID` | USB vendor ID, four lower-case hex digits. Required. |
| `…devicePolicies[].productID` | USB product ID. Empty: every product of the vendor. |
| `…devicePolicies[].serial` | Only the device with this serial number. |
| `…devicePolicies[].nodeName` | Only devices plugged into this node. |
| `…devicePolicies[].namespaces` | Namespaces whose VMs may attach the matching devices. `"*"` allows all. |
| `status.desiredAgents`, `status.readyAgents` | Agent pods wanted and ready. |

```yaml
apiVersion: usbredir.openshift.works/v1alpha1
kind: USBRedirConfig
metadata:
  name: cluster
spec:
  devicePolicies:
  - vendorID: "0529"
    productID: "0001"
    namespaces: [licensing]
```

### USBDevice

Written by the agents; do not create these by hand. The name is the node's short name and the
bus ID, for example `worker-2-1-3.2`. It is deleted when the device is unplugged or the node
is removed.

| Field | Meaning |
| --- | --- |
| `status.nodeName`, `status.busID` | Where the device is. The bus ID is the port (for example `1-3.2`) and changes when the device moves to another port. |
| `status.busNum`, `status.devNum` | Bus and device number, as in `lsusb`. |
| `status.vendorID`, `status.productID`, `status.serial` | What a policy or a selector matches on. |
| `status.manufacturer`, `status.product`, `status.deviceClass`, `status.speed` | Descriptive. |
| `status.interfaces[]` | Interface class, subclass, protocol, and the node's kernel driver bound to it. |
| `status.redirection` | Set while the device is plugged into a VM: namespace and name of the `USBRedirection`, `vmName`, `since`. |
| `status.message` | Why the last attempt to plug the device in failed or ended. |

The operator adds the annotation `usbredir.openshift.works/allowed-namespaces` with the
namespaces the policies allow for the device. It is for display; the policies decide.

### USBRedirection

| Field | Meaning |
| --- | --- |
| `spec.vmName` | The VirtualMachine in the same namespace that gets the device. |
| `spec.device.name` | Name of a `USBDevice`. Pins the redirection to one port of one node. |
| `spec.device.vendorID`, `.productID`, `.serial`, `.nodeName` | Describes the device instead, so the redirection follows it to another port or node. Set either `name` or `vendorID`. |
| `status.phase` | `Pending`, `Connecting` or `Attached`. |
| `status.message` | What is missing, or the agent's last error. |
| `status.deviceName`, `.nodeName`, `.busID`, `.vendorID`, `.productID` | The device this redirection holds. |

```yaml
apiVersion: usbredir.openshift.works/v1alpha1
kind: USBRedirection
metadata:
  name: license-key
  namespace: licensing
spec:
  vmName: license-server
  device:
    vendorID: "0529"
    productID: "0001"
```

A device is held by one `USBRedirection` at a time, also while that redirection's VM is
stopped. When two ask for the same device, the older one gets it. When several devices match
a selector, the one already held is kept, otherwise the first by name is taken.

## Security model

- **Who may use a device** is decided by the cluster admin in `devicePolicies`, by namespace.
  The default is nobody.
- **Who may attach** in an allowed namespace: anyone who can create `USBRedirection`s there.
  The ClusterRoles `usbredirection-editor` and `usbredirection-viewer` aggregate into the
  built-in `admin`, `edit` and `view` roles.
- **The inventory is readable by every authenticated user** (ClusterRoleBinding
  `usbredir-device-viewer`), because the *Attach* dialog lists it. That shows vendor, product,
  serial number and node of every USB device in the cluster. Delete the binding to keep it to
  admins; users then have to be told the IDs of their device.
- **The agent is privileged** and runs as root: an unprivileged container cannot open USB
  device nodes. It uses the `privileged` SCC through a Role in its own namespace.
- **The agent's service account can open the `usbredir` stream of any VM** in the cluster that
  has redirection slots (`get` on `virtualmachineinstances/usbredir`). What it actually plugs
  in where is decided by the `USBRedirection`s and the policies only. Treat the agent's token
  as you would any node-level credential.
- **The USB traffic is encrypted** by the TLS of the API server connections it travels on.
- While a device is redirected, the node's own driver does not have it. For a license key
  that is the point; for a keyboard it means the node loses it until the redirection ends.

## Requirements

- OpenShift with OpenShift Virtualization (KubeVirt with the `clientPassthrough` API).
  Developed on OpenShift 5.0 with KubeVirt v1.9. The console plugin declares console
  plugin API 4.19 or later.
- Nodes need nothing. Secure Boot is fine.
- A registry the cluster can pull from, for a lasting installation.
- To build: Go 1.25 or later, Node.js 22, `podman` (or set `ENGINE=docker`), `oc`.

## Install

    make images push REGISTRY=registry.example.com/usb    # two images
    make deploy REGISTRY=registry.example.com/usb         # CRDs, operator, console plugin
    oc apply -f config/samples/usbredirconfig.yaml        # after editing: start the agents

`make deploy` also turns the console plugin on. `make undeploy` removes everything, including
the CRDs and with them every `USBRedirection`.

Without `REGISTRY`, the manifests point at `quay.io/nr3v0`. No images are published there
yet; build your own until that changes.

Without a registry at hand, `hack/sideload.sh && oc apply -k config/sideload` builds the images
locally and loads them straight into every node's container storage, through a short-lived
privileged pod per node. Good for trying it out, not for keeping: a new or reinstalled node
does not have the images.

## Use

Console:

- **Compute > Hardware devices > USB devices** tab (cluster admin): what is plugged in where,
  *Edit access* to allow projects to use a device, and which VM has it.
- **VirtualMachine > USB devices** tab: *Attach USB device* and the state of each device. If
  the VM has no USB redirection slots yet, attaching adds them to its configuration; the VM
  then has to be restarted once.

The tab sits next to *Configuration* rather than inside it: the Configuration page of the
KubeVirt plugin has a fixed set of sections and no extension point, the tab bar has one.

The *Hardware devices* page also belongs to the KubeVirt plugin, and its two tabs (*PCI host
devices*, *Mediated devices*) are a fixed list with no extension point either. To get a third
tab there, this plugin takes the page over: it registers the exact paths `/hardwaredevices`,
`/hardwaredevices/mediated` and `/hardwaredevices/usb`, which the console prefers over the
KubeVirt plugin's prefix route, and draws the page itself. The two original tabs are rebuilt
from the same source, `permittedHostDevices` of the HyperConverged resource. The cost: if a
later KubeVirt plugin changes its page, this copy hides the change until it is updated. With
the plugin disabled, the original page is back.

Or with `oc`:

    # 1. What is plugged in where
    oc get usbdevices

    # 2. Allow a namespace to use a device (cluster admin)
    oc patch usbredirconfig cluster --type=merge -p \
      '{"spec":{"devicePolicies":[{"vendorID":"0529","productID":"0001","namespaces":["licensing"]}]}}'

    # 3. Give the VM USB redirection slots, once, and restart it
    oc -n licensing patch vm license-server --type=json -p \
      '[{"op":"add","path":"/spec/template/spec/domain/devices/clientPassthrough","value":{}}]'
    virtctl -n licensing restart license-server

    # 4. Plug the device in
    oc apply -f config/samples/usbredirection.yaml
    oc -n licensing get usbredirections

To unplug, delete the `USBRedirection`.

## What happens when

For the guest, every interruption is the device being unplugged and plugged in again.

| Event | Result |
| --- | --- |
| VM live migrates | The stream ends with the old QEMU; the agent plugs the device into the new one. About 10 s. |
| VM restarts | The device is plugged in again as soon as the new instance runs, before the guest has booted. |
| VM is stopped | The redirection goes to `Pending` and keeps the device reserved. |
| Agent pod or its node restarts | The device goes back to the node; the new agent plugs it in again. |
| Device moved to another port or node | A redirection that selects by vendor/product/serial follows it, through the agent of the other node. One that names a `USBDevice` stays with that port. |
| Redirection deleted, or access revoked | The device is unplugged from the VM and the node's own drivers get it back. |

## USB storage in the guest

A file system mounted from a redirected USB stick does not survive the replug on its own.
After a live migration, or any other interruption from the table above, the stick is back in
the VM within seconds, but under a new device name: what was `/dev/sda` returns as
`/dev/sdb`. A mount made by device name still points at the old one, and every access to it
fails with `Input/output error`.

To recover by hand, in the guest:

    sudo umount -l /mnt/key
    sudo mount LABEL=MY_KEY /mnt/key

To have the guest recover by itself, mount by label (or UUID) and on demand instead of by
device name. `lsblk -o NAME,FSTYPE,LABEL,UUID` shows both. Add one line to `/etc/fstab`:

    LABEL=MY_KEY  /mnt/key  exfat  nofail,x-systemd.automount,x-systemd.device-timeout=30s  0 0

and activate it without a reboot. The unit name is the mount point with `/` turned into `-`:

    sudo systemctl daemon-reload
    sudo systemctl start mnt-key.automount

| Option | Why |
| --- | --- |
| `LABEL=…` or `UUID=…` | Finds the stick whatever device name it gets. |
| `nofail` | The guest boots normally when the stick is not attached. |
| `x-systemd.automount` | Mounts on first access. systemd drops the mount when the device goes away and mounts again on the next access after it is back. |
| `x-systemd.device-timeout=30s` | An access while the stick is away waits this long for it instead of the default 90 s. |

What this does not change:

- An access during the gap (about 6 to 10 s for a live migration) waits or fails.
- A program that holds a file on the stick open across the gap gets an error and has to open
  the file again. Software that reads its key file once per check is fine; software that
  keeps it open is not.
- Writes that had not reached the stick when the stream ended are lost. Mount read-only
  (`ro` in the options) if the guest only reads from it.

This configuration follows from how systemd handles removable devices; it has not yet been
run through a live migration with this operator. The replug itself cannot be avoided: the
redirection stream belongs to one QEMU process and cannot be handed to the one on the
migration target.

## Troubleshooting

Start with the message of the redirection; it names what is missing.

    oc -n <namespace> get usbredirections
    oc get usbredirconfig cluster
    oc get usbdevices -o wide
    oc -n usbredir-operator logs deployment/usbredir-operator
    oc -n usbredir-operator logs -l app.kubernetes.io/name=usbredir-agent --prefix

| Message or symptom | Cause |
| --- | --- |
| `USB redirection is not set up: there is no USBRedirConfig named "cluster"` | Create the `USBRedirConfig`. |
| `no such USB device is plugged into a node running the agent` | The selector matches nothing in `oc get usbdevices`. Check the IDs (lower-case hex) and `spec.nodeSelector` of the config. |
| `namespace "…" is not allowed to use this USB device` | No device policy allows the namespace. |
| `the USB device is held by another USBRedirection` | One device, one redirection. `oc get usbdevices` shows the VM that has it. |
| `virtual machine "…" is not running` | Start it. The device stays reserved. |
| `virtual machine "…" runs without USB redirection` | Add `clientPassthrough: {}` and restart the VM. A running VM does not get slots without a restart. |
| Stays in `Connecting` | The message is the agent's last error, from the API server or from `usbredirect`. All four slots in use is one cause; see the agent's log on the device's node. |
| No `USBDevice` for a stick | No agent on that node (`nodeSelector`), or the device is a hub. |
| `Input/output error` on a mounted USB stick after a live migration | The stick was replugged and has a new device name. See [USB storage in the guest](#usb-storage-in-the-guest). |

To try the stream without the operator's bookkeeping, run the `redirect` subcommand in the
agent pod of the device's node, with the bus and device number from `oc get usbdevice -o yaml`:

    oc -n usbredir-operator exec <agent pod> -- \
      usbredir-operator redirect --namespace licensing --vm license-server --bus 1 --dev 4

In a Linux guest, `lsusb` and `dmesg` show the device arriving like any other hotplug.

## Limits

- Tested with a Fedora guest and a composite HID device: plug in across nodes, live migration,
  agent restart, VM restart, deletion. Not tested: Windows guests (they need nothing installed
  either, in principle), a real license dongle, bulk-heavy or isochronous devices, physically
  moving a device, revoking access while attached.
- The console pages type-check, build and load as a plugin, but have not been reviewed in a
  browser.
- The traffic goes through the API server and virt-handler. Fine for a license key, slow for
  mass storage.
- A mounted USB stick goes stale at every replug, including live migration, unless the guest
  mounts it as described in [USB storage in the guest](#usb-storage-in-the-guest). That is
  the one case where the guest needs configuration.
- A VM has four redirection slots; `virtctl usbredir` uses the same ones.
- Software that checks its license key continuously sees it missing for the seconds of a
  live migration.
- The operator image is based on CentOS Stream 10: UBI has no `usbredirect`.
- No metrics, no Kubernetes events, no OLM bundle. See [TODO.md](TODO.md).

## Development

    make help        # the targets
    make test        # go vet, go test, plugin type check
    make generate    # after changing api/v1alpha1: deepcopy code and CRDs
    make images      # build both images

Layout:

| Path | What |
| --- | --- |
| `api/v1alpha1/` | The three kinds. `zz_generated.deepcopy.go` is generated. |
| `cmd/main.go` | The one binary: `manager`, `agent`, `redirect`. |
| `internal/controller/` | `config_controller.go` (agent DaemonSet, policy annotations), `redirection_controller.go` (which device a redirection gets). |
| `internal/agent/` | The per-node loop: inventory and sessions. |
| `internal/usb/` | Reading USB devices from sysfs. |
| `internal/redirect/` | The stream: WebSocket to the VMI, `usbredirect`, and the bridge between them. |
| `console-plugin/` | OpenShift console dynamic plugin (TypeScript, React, PatternFly 6). |
| `config/` | Kustomize: `crd`, `rbac`, `manager`, `console-plugin`, `default` (all of it), `sideload` (images on the nodes), `samples`. |
| `hack/` | `sideload.sh`, `console-plugin.sh enable\|disable`. |
| `.github/workflows/ci.yml` | Tests and build on push and pull request. |

The Go module is `github.com/nr3v0/usbredir-operator`. If the repository lives elsewhere,
change the module path in `go.mod` and the imports, and the image names in `Makefile` and
`config/`.

## Attribution

The hard parts are other people's work. USB redirection into the VM is a
[KubeVirt](https://kubevirt.io/) feature on top of QEMU's `usb-redir` device, and the device
side is the `usbredirect` tool of the [usbredir](https://gitlab.freedesktop.org/spice/usbredir)
project, which the operator image installs from CentOS Stream and runs unmodified. The
operator is built with [controller-runtime](https://github.com/kubernetes-sigs/controller-runtime)
and [gorilla/websocket](https://github.com/gorilla/websocket); the console plugin with the
[OpenShift console dynamic plugin SDK](https://github.com/openshift/console/tree/main/frontend/packages/console-dynamic-plugin-sdk)
and [PatternFly](https://www.patternfly.org/). Licenses and details are in [NOTICE](NOTICE).

The code and documentation were written with [Claude Code](https://claude.com/claude-code)
(Anthropic), directed and tested on a real cluster by the author.

This is a personal project. It is not a Red Hat product and is not supported by Red Hat or by
the KubeVirt project.

## License

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
