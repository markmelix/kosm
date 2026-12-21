build:
    go build ./...

install:
    #!/usr/bin/env bash
    set -euo pipefail

    destination=$(go env GOBIN)
    if [[ -z $destination ]]; then
        go_path=$(go env GOPATH)
        separator=:
        if [[ $(go env GOHOSTOS) == windows ]]; then
            separator=';'
        fi
        destination="${go_path%%"$separator"*}/bin"
    fi

    go build -o "$destination/kosm$(go env GOEXE)" ./cmd/kosm-cli

build-cli:
    go build -o bin/kosm ./cmd/kosm-cli

test:
    go test -race ./...

lint:
    {{golangci}} run ./...

fmt: fmt-go fmt-shell fmt-md fmt-yaml fmt-toml fmt-py

fmt-check: fmt-go-check fmt-shell-check fmt-md-check fmt-yaml-check fmt-toml-check fmt-py-check

test-integration:
    bash tests/run.sh

test-e2e:
    bash tests/run.sh e2e

fuzz:
    go test -run=^$ -fuzz=^FuzzExtract$ -fuzztime=15s -parallel=2 ./internal/buildcontext

release-patch:
    bash scripts/release.sh tag patch

release-minor:
    bash scripts/release.sh tag minor

release-major:
    bash scripts/release.sh tag major

fmt-go:
    {{golangci}} fmt ./...

fmt-go-check:
    {{golangci}} fmt --diff ./...

lint-shell:
    git ls-files -co --exclude-standard -z -- '*.sh' | xargs -0 -r uvx --from shellcheck-py==0.11.0.1 shellcheck

fmt-shell:
    uvx --from shfmt-py==4.3.0 shfmt -i 2 -ci -w .

fmt-shell-check:
    uvx --from shfmt-py==4.3.0 shfmt -i 2 -ci -d .

lint-md:
    npx --yes markdownlint-cli@0.50.1 --dot --ignore-path .gitignore "**/*.md"

fmt-md:
    npx --yes prettier@3.10.2 --write "**/*.md"

fmt-md-check:
    npx --yes prettier@3.10.2 --check "**/*.md"

lint-yaml:
    uvx yamllint==1.38.0 .

fmt-yaml:
    npx --yes prettier@3.10.2 --write "**/*.{yaml,yml}"

fmt-yaml-check:
    npx --yes prettier@3.10.2 --check "**/*.{yaml,yml}"

lint-toml:
    uvx taplo==0.9.3 lint

fmt-toml:
    uvx taplo==0.9.3 format

fmt-toml-check:
    uvx taplo==0.9.3 format --check

lint-py:
    uvx ruff==0.17.5 check .

fmt-py:
    uvx ruff==0.17.5 format .

fmt-py-check:
    uvx ruff==0.17.5 format --check .

vuln-check:
    GOTOOLCHAIN=go1.26.12 go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 ./...

lint-dockerfile:
    uvx --from hadolint-py==2.16.1.0 hadolint --failure-threshold warning docker/Dockerfile.controller docker/Dockerfile.api

links-check:
    lychee --config lychee.toml .

kustomize-check:
    {{kustomize}} build install > /dev/null
    {{kustomize}} build install-remote > /dev/null

qg *args:
    uvx --from quality-graph-cli==0.2.7 --with quality-graph-github==0.2.7 qg {{args}}

golangci := 'GOTOOLCHAIN=go1.26.12 go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2'

kustomize := 'go run sigs.k8s.io/kustomize/kustomize/v5@v5.8.2'
