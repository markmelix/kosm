golangci := 'GOTOOLCHAIN=go1.26.10 go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.12.2'

build:
    go build ./...

build-cli:
    go build -o bin/kosm ./cmd/kosm-cli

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

qg *args:
    uvx --from quality-graph-cli==0.2.7 --with quality-graph-github==0.2.7 qg {{args}}

lint:
    {{golangci}} run ./...

test:
    go test ./...

fmt: fmt-go fmt-md

fmt-go:
    {{golangci}} fmt ./...

fmt-check: fmt-go-check fmt-md-check

fmt-go-check:
    {{golangci}} fmt --diff ./...

lint-md:
    npx --yes markdownlint-cli@0.50.1 --dot --ignore-path .gitignore "**/*.md"

fmt-md:
    npx --yes prettier@3.10.2 --write "**/*.md"

fmt-md-check:
    npx --yes prettier@3.10.2 --check "**/*.md"

release-patch:
    bash scripts/release.sh tag patch

release-minor:
    bash scripts/release.sh tag minor

release-major:
    bash scripts/release.sh tag major
