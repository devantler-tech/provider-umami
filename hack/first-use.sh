#!/usr/bin/env bash
# Follow the README as a new user would, on a cluster that already runs the
# provider: apply the example provider config and every example resource, wait
# until all are ready, and delete them again.
#
# The examples are applied as they are. Only the placeholder login and the
# address are replaced, so that the provider talks to the tests' fake Umami,
# which runs in the same cluster. No Umami is needed and nothing leaves the
# cluster.
#
# Usage: make first-use, after make local-deploy.

set -euo pipefail

: "${KIND:=kind}" "${KUBECTL:=kubectl}" "${KIND_CLUSTER_NAME:=local-dev}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IMAGE=fake-api:first-use
BASE_URL=http://fake-api.default.svc:8000

# Never touch another cluster than the disposable one.
kubectl() { command "${KUBECTL}" --context "kind-${KIND_CLUSTER_NAME}" "$@"; }

work="$(mktemp -d)"
show_state() {
	status=$?
	rm -rf "${work}"
	if ((status != 0)); then
		kubectl get managed -A -o yaml || true
		kubectl -n crossplane-system logs -l pkg.crossplane.io/provider=provider-umami --tail=50 || true
	fi
}
trap show_state EXIT

echo "==> Starting the fake Umami"
(cd "${ROOT}" && CGO_ENABLED=0 GOOS=linux go build -o "${work}/fake-api" ./hack/fake-api)
printf 'FROM scratch\nCOPY fake-api /fake-api\nUSER 65532\nENTRYPOINT ["/fake-api"]\n' >"${work}/Dockerfile"
docker build --quiet --tag "${IMAGE}" "${work}"
"${KIND}" load docker-image "${IMAGE}" --name "${KIND_CLUSTER_NAME}"
# A fake of an earlier run could be an older build.
kubectl -n default delete deployment,service fake-api --ignore-not-found
kubectl -n default create deployment fake-api --image="${IMAGE}" --port=8000
kubectl -n default expose deployment fake-api --port=8000
kubectl -n default rollout status deployment/fake-api --timeout=2m

echo "==> Configuring the provider with the examples"
sed -e "s|https://umami.example.com|${BASE_URL}|" -e "s|REPLACE_WITH_ADMIN_USERNAME|admin|" \
	-e "s|REPLACE_WITH_ADMIN_PASSWORD|fake-admin-password|" \
	"${ROOT}/examples/providerconfig/secret.yaml" >"${work}/secret.yaml"
for value in "${BASE_URL}" admin fake-admin-password; do
	grep -q "\"${value}\"" "${work}/secret.yaml"
done
kubectl apply -f "${work}/secret.yaml"
kubectl apply -f "${ROOT}/examples/providerconfig/clusterproviderconfig.yaml"

echo "==> Creating the example resources"
resources=(team/example website/example user/example teamuser/example)
for file in team website user teamuser; do
	kubectl apply -f "${ROOT}/examples/${file}.yaml"
done
for resource in "${resources[@]}"; do
	name="${resource/\//.umami.m.crossplane.io/}"
	kubectl -n default wait "${name}" --for=condition=Ready --timeout=2m
	kubectl -n default wait "${name}" --for=condition=Synced --timeout=1m
done

echo "==> Deleting them"
for file in teamuser user website team; do
	kubectl delete -f "${ROOT}/examples/${file}.yaml" --timeout=1m
done

echo "The examples work: the provider created the team, website, user and membership, and deleted them."
