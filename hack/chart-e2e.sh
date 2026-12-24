#!/usr/bin/env bash
# Installs the chart on a throwaway kind cluster and checks what the chart promises:
#   1. a namespace that enforces Pod Security "restricted" admits the pod,
#   2. `helm test` passes, also when the NetworkPolicy lets in one other namespace only,
#   3. a flag survives SIGKILL of the server process and a forced delete of the pod,
#   4. `helm upgrade` to a higher chart version works (the StatefulSet has fields
#      that cannot change, and a version label in one of them would block it),
#   5. a static API key from a Secret works,
#   6. the restore drill: back up, delete the volume, install again, restore;
#      the flag and an API key made in the API are back.
#
# Needs: docker, kind, helm, kubectl, curl, openssl. Build the image first: make image
# Keep the cluster for a look around: KEEP=1 hack/chart-e2e.sh
set -euo pipefail
cd "$(dirname "$0")/.."

CLUSTER=bullship-e2e
NS=bullship-e2e
IMAGE=${IMAGE:-bullship:dev}
PORT=18080

# This script must never touch another cluster. It uses its own kubeconfig, drops
# the variables that can point helm somewhere else, and names the kind context in
# every kubectl and helm call.
export KUBECONFIG="${E2E_KUBECONFIG:-${TMPDIR:-/tmp}/bullship-e2e.kubeconfig}"
unset HELM_KUBEAPISERVER HELM_KUBETOKEN HELM_KUBECONTEXT HELM_NAMESPACE
kubectl() { command kubectl --context "kind-$CLUSTER" "$@"; }
helm() { command helm --kube-context "kind-$CLUSTER" "$@"; }

PF=""
stop_forward() {
	[ -n "$PF" ] || return 0
	kill "$PF" 2>/dev/null || true
	wait "$PF" 2>/dev/null || true
	PF=""
}
cleanup() {
	stop_forward
	[ -n "${KEEP:-}" ] || kind delete cluster --name "$CLUSTER"
}
trap cleanup EXIT

kind delete cluster --name "$CLUSTER" 2>/dev/null || true
kind create cluster --name "$CLUSTER" --wait 120s
kind load docker-image "$IMAGE" --name "$CLUSTER"

kubectl create namespace "$NS"
kubectl label namespace "$NS" pod-security.kubernetes.io/enforce=restricted pod-security.kubernetes.io/enforce-version=latest
TOKEN=$(openssl rand -hex 32)
kubectl -n "$NS" create secret generic bullship-admin --from-literal=admin-token="$TOKEN"
# The Secret an application would read its server key from.
SHOP=$(openssl rand -hex 32)
kubectl -n "$NS" create secret generic shop-flags --from-literal=token="$SHOP"

# install <chart> [more helm flags]
install() {
	local chart=$1
	shift
	helm upgrade --install bullship "$chart" -n "$NS" --wait --timeout 120s \
		--set auth.existingSecret=bullship-admin \
		--set image.repository="${IMAGE%:*}" --set image.tag="${IMAGE##*:}" \
		--set-json 'staticKeys=[{"name":"shop","type":"server","env":"production","secret":{"name":"shop-flags","key":"token"}}]' \
		--set networkPolicy.enabled=true "$@"
}

# forward (re)opens a tunnel to the Service and waits until the server answers.
forward() {
	stop_forward
	# "command kubectl", not the function above: a function in the background runs
	# in a subshell, and $! would be the subshell, so the tunnel would outlive the kill.
	command kubectl --context "kind-$CLUSTER" -n "$NS" port-forward svc/bullship "$PORT:80" >/dev/null &
	PF=$!
	for _ in $(seq 1 50); do
		curl -fsS -o /dev/null "http://127.0.0.1:$PORT/readyz" 2>/dev/null && return 0
		sleep 0.2
	done
	echo "the server did not answer through the port-forward"
	return 1
}

api() { curl -fsS -H "Authorization: Bearer $TOKEN" "$@"; }

flag_is_there() {
	forward
	api "http://127.0.0.1:$PORT/api/flags" | grep -q '"key":"e2e".*"enabled":true' || { echo "the flag did not survive $1"; exit 1; }
}

# wait_pod <jsonpath> <old value>: waits until the value changes and the pod is ready.
wait_pod() {
	local now
	for _ in $(seq 1 120); do
		now=$(kubectl -n "$NS" get pod bullship-0 -o jsonpath="{$1} {.status.conditions[?(@.type==\"Ready\")].status}" 2>/dev/null || true)
		[ -n "$now" ] && [ "${now%% *}" != "$2" ] && [ "${now##* }" = "True" ] && return 0
		sleep 1
	done
	echo "the pod did not come back"
	kubectl -n "$NS" describe pod bullship-0 | tail -20
	return 1
}

install charts/bullship
helm test bullship -n "$NS"

forward
curl -fsS -o /dev/null -H "Authorization: Bearer $SHOP" "http://127.0.0.1:$PORT/api/environments/production/config" ||
	{ echo "the static key from the Secret does not work"; exit 1; }
api -o /dev/null -X PUT -d '{"description":"written before the kills"}' "http://127.0.0.1:$PORT/api/flags/e2e"
api -o /dev/null -X PUT -d '{"enabled":true,"default":true}' "http://127.0.0.1:$PORT/api/environments/production/flags/e2e"

# SIGKILL to the process on the node: no shutdown code runs, as on a power loss.
# (A pod delete sends SIGTERM first, even with --grace-period=0.)
restarts=$(kubectl -n "$NS" get pod bullship-0 -o jsonpath='{.status.containerStatuses[0].restartCount}')
docker exec "$CLUSTER-control-plane" pkill -KILL -x bullship
wait_pod '.status.containerStatuses[0].restartCount' "$restarts"
flag_is_there "the SIGKILL"

# A forced delete: the StatefulSet must bring up a new pod on the same volume.
uid=$(kubectl -n "$NS" get pod bullship-0 -o jsonpath='{.metadata.uid}')
kubectl -n "$NS" delete pod bullship-0 --grace-period=0 --force
wait_pod '.metadata.uid' "$uid"
flag_is_there "the pod delete"

# Upgrade to a higher chart version, with the API open to one other namespace only.
pkg=$(mktemp -d)
helm package charts/bullship --version 9.9.9 --app-version 9.9.9 -d "$pkg" >/dev/null
install "$pkg/bullship-9.9.9.tgz" --set-json 'networkPolicy.ingressFrom=[{"namespaceSelector":{"matchLabels":{"kubernetes.io/metadata.name":"another-namespace"}}}]'
kubectl -n "$NS" rollout status statefulset/bullship --timeout=120s
helm test bullship -n "$NS"
flag_is_there "the upgrade"

# The restore drill, as docs/operations/backup-restore.md describes it.
KEY=$(api -X POST -d '{"name":"drill","type":"server","env":"production"}' "http://127.0.0.1:$PORT/api/api-keys" | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
[ -n "$KEY" ] || { echo "no API key was made"; exit 1; }
BACKUP="$pkg/backup.db"
kubectl -n "$NS" exec bullship-0 -- /bullship backup - > "$BACKUP"
[ "$(head -c 15 "$BACKUP")" = "SQLite format 3" ] || { echo "the backup is not a database"; exit 1; }
stop_forward
helm uninstall bullship -n "$NS" --wait
kubectl -n "$NS" delete pvc data-bullship-0 --wait
install "$pkg/bullship-9.9.9.tgz"
forward
if api "http://127.0.0.1:$PORT/api/flags" | grep -q '"key":"e2e"'; then echo "the new volume is not empty"; exit 1; fi
kubectl -n "$NS" exec -i bullship-0 -- /bullship restore - < "$BACKUP"
uid=$(kubectl -n "$NS" get pod bullship-0 -o jsonpath='{.metadata.uid}')
kubectl -n "$NS" delete pod bullship-0
wait_pod '.metadata.uid' "$uid"
flag_is_there "the restore"
curl -fsS -o /dev/null -H "Authorization: Bearer $KEY" "http://127.0.0.1:$PORT/api/environments/production/config" ||
	{ echo "the API key did not come back"; exit 1; }

echo "chart e2e: ok"
