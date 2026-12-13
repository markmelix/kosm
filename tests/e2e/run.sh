#!/usr/bin/env bash
set -euo pipefail

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
export GOOS=linux CGO_ENABLED=0
GOARCH=$(kubectl get nodes -o jsonpath='{.items[0].status.nodeInfo.architecture}')
export GOARCH

(cd ../.. && go build -o "$work/kosm" ./cmd/kosm-cli)
go test -c -o "$work/scenario" .

ip=$(kubectl -n default get service traefik -o jsonpath='{.spec.clusterIP}')
sed "s/TRAEFIK_IP/$ip/" environment/client.yaml | kubectl -n kosm-test create -f -
kubectl -n kosm-test wait --for=condition=Ready pod/client --timeout=90s
tar -C "$work" -cf - kosm scenario | kubectl -n kosm-test exec -i client -- tar -C /tmp -xf -
kubectl -n kosm-test exec client -- /tmp/scenario -deployed -test.v -test.timeout=6m
