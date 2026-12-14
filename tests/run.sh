#!/usr/bin/env bash
set -euo pipefail

export KOSM_TEST_SUITE="${1:-integration}"
case "$KOSM_TEST_SUITE" in
  integration) suite=TestIntegration ;;
  e2e) suite=TestE2E ;;
  *) exit 2 ;;
esac

work=$(mktemp -d)
cluster="kosm-$(openssl rand -hex 5)"
image=
export PATH="$work:$PATH"
export KUBECONFIG="$work/config"
export KOSM_TEST_CLUSTER="$cluster"

cleanup() {
  if [[ -x $work/kind ]]; then
    kind delete cluster --name "$cluster" || echo "Could not remove $cluster" >&2
  fi
  if [[ -n ${image:-} ]]; then
    docker image rm "$image" || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT

GOBIN="$work" go install sigs.k8s.io/kind@v0.30.0
if [[ $KOSM_TEST_SUITE == integration ]]; then
  go build -o "$work/kosm" ./cmd/kosm-cli
fi
kind create cluster --name "$cluster" --wait 120s
for component in controller api; do
  file=Dockerfile
  if [[ $component == api ]]; then
    file=Dockerfile.api
  fi
  image="kosm-test/$component:$cluster"
  docker build -f "$file" -t "$image" .
  kind load docker-image --name "$cluster" "$image"
  docker image rm "$image"
  image=
done

cd tests
go test -count=1 -timeout 15m -v -run "^$suite$" ./integration
