# TODO

Roughly in order of how much each one matters for real use.

## Before a customer relies on it

- [ ] Test with the real license dongle and its vendor software (Sentinel/HASP, CodeMeter,
      and the like), including how the software reacts to the unplug and replug of a live
      migration.
- [ ] Test the automount configuration from the README (*USB storage in the guest*) across
      a live migration. Seen on the test cluster: a stick mounted by device name gives
      `Input/output error` after migrating, because it returns as a new device.
- [ ] Test a Windows guest. Nothing should be needed in the guest, but it has not been tried.
- [ ] Review the console pages in a browser: the VM *USB devices* tab, the *Attach* dialog,
      *Compute > Hardware devices* with its *USB devices* tab and the *Edit access* dialog.
      So far they only type-check, build and load. For *Hardware devices*, compare the *PCI
      host devices* and *Mediated devices* tabs with the KubeVirt plugin's own (disable this
      plugin to see them), with entries in `permittedHostDevices`.
- [ ] Ask the KubeVirt plugin for an extension point on the *Hardware devices* page, so this
      plugin can add its tab instead of replacing the page.
- [ ] Test the paths that were not exercised: revoking a policy while a device is attached,
      physically moving a stick to another port and to another node, two redirections racing
      for one device, all four slots of a VM in use.
- [ ] Publish images to a registry and deploy from there. The test cluster runs sideloaded
      `localhost/…:dev` images, which a new or reinstalled node does not have.

## Security

- [ ] Narrow the agent's permission. Its service account can open the `usbredir` stream of
      every VM in the cluster. Option: the operator creates a RoleBinding only in namespaces
      that have a `USBRedirection`, and removes it with the last one.
- [ ] Decide whether the `USBDevice` inventory should be readable by every authenticated user
      by default (`usbredir-device-viewer`). Alternative: show users only devices allowed for
      their namespace, through a namespaced view object.
- [ ] Have someone other than the author review the privileged agent and the RBAC.
- [ ] Pin base images by digest and add an image scan to CI.

## Robustness

- [ ] Shorten the live migration gap (about 10 s). Find out where the time goes: detection of
      the ended stream, the 5 s retry, or the VMI not yet `Running` on the target.
- [ ] Report "no free redirection slot" as a clear message rather than the raw error.
- [ ] Tell the user when a VM has `clientPassthrough` in its spec but the running instance
      does not yet (restart required), separately from "not enabled at all".
- [ ] Liveness and readiness probes for the agent; resource limits for all three workloads.
- [ ] Decide what `USBRedirConfig` deletion should do to attached devices, and test it.
- [ ] Devices without a serial number: two identical sticks can only be told apart by node or
      port. Document a recommendation or add a selector by port.

## Observability

- [ ] Kubernetes events on `USBRedirection` (attached, detached, failed and why).
- [ ] Conditions on `USBRedirection` next to the phase.
- [ ] Prometheus metrics (attached devices, reconnects, stream bytes) and a ServiceMonitor.
      The manager's metrics endpoint is switched off today.

## Tests

- [ ] envtest tests for both controllers. Today only the policy and selector logic and the
      stream bridge have unit tests.
- [ ] Unit tests for the agent's session handling and for `internal/usb` against a fake sysfs.
- [ ] An end-to-end test that can run against a cluster with a known device.
- [ ] Measure throughput with a bulk device to put a number on "slow for mass storage".

## Packaging

- [ ] Versioned releases: tags, image tags that are not `latest`, a release workflow.
- [ ] OLM bundle and catalog, so it installs from OperatorHub like other operators.
- [ ] Multi-architecture images (arm64).
- [ ] A UBI-based operator image, by building `usbredirect` from source in a build stage, if
      a CentOS Stream base is not acceptable.
- [ ] Translations for the console plugin; `locales/en` is an empty placeholder.

## Housekeeping

- [ ] Rename the working directory: it is still called `usbip-on-ocp` from the first,
      USB/IP-based version.
- [ ] Confirm the Go module path and image names (`github.com/nr3v0/usbredir-operator`,
      `quay.io/nr3v0/…`) match where the repository and images end up.
- [ ] Run the GitHub Actions workflow once; it was written but has not run.
- [ ] Check the Mermaid diagrams in `README.md` as GitHub renders them.
- [ ] Remove the test leftovers from the development cluster: namespace `usbip-test`, and the
      unused `localhost/usbip-*:dev` images in the nodes' container storage.
