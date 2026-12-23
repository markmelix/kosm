#!/usr/bin/env bash
set -euo pipefail

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
umask 077

issue_certificate() {
  local name=$1 secret=$2
  openssl req -new -newkey rsa:2048 -nodes -subj "/CN=$name" \
    -keyout "$work/tls.key" -out "$work/request" 2>/dev/null
  echo "subjectAltName=DNS:$name" >"$work/extensions"
  openssl x509 -req -in "$work/request" -CA "$work/ca.crt" -CAkey "$work/ca.key" \
    -CAcreateserial -days 1 -extfile "$work/extensions" -out "$work/tls.crt"
  kubectl -n kosm-test create secret generic "$secret" --from-file="$work/ca.crt" \
    --from-file="$work/tls.key" --from-file="$work/tls.crt"
}

kubectl create namespace kosm-test
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=kosm-test-ca \
  -addext basicConstraints=critical,CA:TRUE -keyout "$work/ca.key" -out "$work/ca.crt" 2>/dev/null
overlay=.
identity=dex
if [[ ${KOSM_TEST_SUITE:-integration} == e2e ]]; then
  overlay=../e2e/environment
  identity=keycloak
  issue_certificate api.kosm.test kosm-api-tls
  issue_certificate api.github.com git-fixture-tls
  kubectl -n kosm-test create configmap test-ca --from-file="$work/ca.crt"
  openssl rand -hex 24 | tr -d '\n' >"$work/password"
  kubectl -n kosm-test create secret generic e2e-user --from-file="$work/password"
fi
issue_certificate "$identity" "$identity-tls"
issue_certificate kosm-buildkit buildkit-tls
issue_certificate kosm-api kosm-buildkit-client
kubectl -n kosm-test create secret generic kosm-harbor-build --from-literal='.dockerconfigjson={"auths":{}}'

helm install traefik traefik --repo https://traefik.github.io/charts --version 37.1.1 \
  --set service.type=ClusterIP --set providers.kubernetesCRD.enabled=false --wait --timeout 3m
kubectl kustomize "$overlay" | sed "s/:local$/:${KOSM_TEST_CLUSTER:?}/" | kubectl apply -f -
if [[ ${KOSM_TEST_SUITE:-integration} == e2e ]]; then
  fixture_ip=$(kubectl -n kosm-test get service git-fixture -o jsonpath='{.spec.clusterIP}')
  kubectl -n kosm-test patch deployment kosm-api --type=merge \
    -p "{\"spec\":{\"template\":{\"spec\":{\"hostAliases\":[{\"ip\":\"$fixture_ip\",\"hostnames\":[\"api.github.com\"]}]}}}}"
fi
kubectl wait --for=condition=Established crd/kosmservices.platform.kosm.io --timeout=60s
kubectl -n kosm-test wait --for=condition=Ready "pod/$identity" pod/buildkit --timeout=180s
kubectl -n kosm-test rollout status deployment/kosm-controller --timeout=120s
kubectl -n kosm-test rollout status deployment/kosm-api --timeout=120s
