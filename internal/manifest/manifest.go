// Package manifest reads and validates the Kosm application manifest.
package manifest

import (
	"errors"
	"fmt"
	"io"

	"github.com/BurntSushi/toml"
	"github.com/markmelix/kosm/internal/api"
)

var errServiceName = errors.New(
	"service name must be an unreserved DNS label of up to 40 characters, starting with a lowercase letter",
)

type Manifest struct {
	Postgres struct {
		Enabled   bool   `toml:"enabled"`
		Cluster   string `toml:"cluster"`
		Retention string `toml:"retention"`
	} `toml:"postgres"`
	Version int `toml:"version"`
	Service struct {
		Domain string `toml:"domain"`
		Name   string `toml:"name"`
		Port   int    `toml:"port"`
	} `toml:"service"`
}

var (
	errPostgres = errors.New(
		"postgres requires a cluster name and a retain or delete policy",
	)
	errUnknownManifestField = errors.New("unsupported field")
	errManifestVersion      = errors.New("manifest version must be 1")
	errServicePort          = errors.New("service port must be between 1 and 65535")
	errDomain               = errors.New("domain must be a lowercase DNS hostname")
)

func Parse(file string, input io.Reader) (Manifest, error) {
	var config Manifest

	metadata, err := toml.NewDecoder(input).Decode(&config)
	if err != nil {
		return config, fmt.Errorf("decode manifest: %w", err)
	}

	if keys := metadata.Undecoded(); len(keys) != 0 {
		return config, fmt.Errorf("%s: %w %s", file, errUnknownManifestField, keys[0])
	}

	if config.Version != 1 {
		return config, errManifestVersion
	}

	if !api.ValidName(config.Service.Name) {
		return config, errServiceName
	}

	if config.Service.Domain != "" && !api.ValidDomain(config.Service.Domain) {
		return config, errDomain
	}

	if config.Service.Port < 1 || config.Service.Port > 65535 {
		return config, errServicePort
	}

	if !config.Postgres.Enabled {
		config.Postgres.Cluster = ""
		config.Postgres.Retention = ""
	} else if config.Postgres.Retention == "" {
		config.Postgres.Retention = api.Retain
	}

	if config.Postgres.Enabled &&
		(config.Postgres.Cluster == "" || !api.ValidPostgres(config.Postgres.Cluster, config.Postgres.Retention)) {
		return config, errPostgres
	}

	return config, nil
}
