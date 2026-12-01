#!/usr/bin/env bash
# Turns the usbredir console plugin on or off in the console operator's configuration.
#   hack/console-plugin.sh enable|disable
set -euo pipefail
PLUGIN=usbredir-plugin

index=$(oc get console.operator.openshift.io cluster -o json |
  python3 -c 'import json, sys
plugins = json.load(sys.stdin)["spec"].get("plugins") or []
print(plugins.index(sys.argv[1]) if sys.argv[1] in plugins else -1)' "$PLUGIN")

case ${1:-} in
  enable)
    if [ "$index" = -1 ]; then
      oc patch console.operator.openshift.io cluster --type=json \
        -p "[{\"op\":\"add\",\"path\":\"/spec/plugins/-\",\"value\":\"$PLUGIN\"}]"
    fi ;;
  disable)
    if [ "$index" != -1 ]; then
      # "test" makes the patch fail, rather than drop another plugin, if the list changed.
      oc patch console.operator.openshift.io cluster --type=json \
        -p "[{\"op\":\"test\",\"path\":\"/spec/plugins/$index\",\"value\":\"$PLUGIN\"},{\"op\":\"remove\",\"path\":\"/spec/plugins/$index\"}]"
    fi ;;
  *) echo "usage: $0 enable|disable" >&2; exit 2 ;;
esac
