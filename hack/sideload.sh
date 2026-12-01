#!/usr/bin/env bash
# Builds the images on this machine and loads them straight into the container storage of
# every node, as localhost/usbredir-operator:dev and localhost/usbredir-console-plugin:dev.
# No registry involved. For development; see config/sideload.
#   hack/sideload.sh [operator] [plugin]      (default: both)
set -euo pipefail
cd "$(dirname "$0")/.."
ENGINE=${ENGINE:-podman}
# Host networking for the build steps: no dependency on the rootless network setup.
BUILD_FLAGS=${BUILD_FLAGS:---network=host}
what=("$@"); [ ${#what[@]} -eq 0 ] && what=(operator plugin)

tmp=$(mktemp -d)
trap 'rm -r "$tmp"' EXIT

refs=()
for w in "${what[@]}"; do
  case $w in
    operator) name=usbredir-operator context=. ;;
    plugin)   name=usbredir-console-plugin context=console-plugin ;;
    *) echo "unknown image: $w" >&2; exit 2 ;;
  esac
  "$ENGINE" build $BUILD_FLAGS -t "localhost/$name:dev" "$context"
  refs+=("localhost/$name:dev")
done
"$ENGINE" save -m -o "$tmp/images.tar" "${refs[@]}"

# One short-lived privileged pod per node, to reach the node's own podman (whose storage is
# CRI-O's). The "tools" image of the release is on every node already.
NS=usbredir-operator
tools=$(oc adm release info --image-for=tools)
oc get namespace "$NS" >/dev/null 2>&1 || oc apply -f config/default/namespace.yaml
for node in $(oc get nodes -o jsonpath='{.items[*].metadata.name}'); do
  echo "== $node"
  pod=sideload-${node%%.*}
  oc -n "$NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: $pod
spec:
  nodeName: $node
  hostPID: true
  restartPolicy: Never
  terminationGracePeriodSeconds: 0
  tolerations: [{operator: Exists}]
  containers:
  - name: host
    image: $tools
    command: [sleep, "900"]
    securityContext: {privileged: true, runAsUser: 0}
    volumeMounts: [{name: host, mountPath: /host}]
  volumes:
  - name: host
    hostPath: {path: /}
EOF
  oc -n "$NS" wait --for=condition=Ready "pod/$pod" --timeout=120s >/dev/null
  oc -n "$NS" exec -i "$pod" -- chroot /host podman load -q < "$tmp/images.tar"
  oc -n "$NS" delete pod "$pod" --wait=false >/dev/null
done
