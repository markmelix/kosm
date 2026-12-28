// Package manifest reads and validates the Kosm application manifest.
package manifest

import (
	"errors"
	"fmt"
	"io"
	"slices"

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
	errServicePort          = errors.New("service port must be between 1 and 65535")
	errDomain               = errors.New("domain must be a lowercase DNS hostname")
)

func Parse(file string, input io.Reader) (Manifest, error) {
	var config Manifest

	metadata, err := toml.NewDecoder(input).Decode(&config)
	if err != nil {
		return config, fmt.Errorf("decode manifest: %w", err)
	}

	if key := UnsupportedField(metadata); key != nil {
		return config, fmt.Errorf("%s: %w %s", file, errUnknownManifestField, key)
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

func UnsupportedField(metadata toml.MetaData, delegated ...string) toml.Key {
	for _, key := range metadata.Undecoded() {
		if len(key) == 1 && key[0] == "version" {
			continue
		}

		if len(delegated) != 0 && len(key) >= len(delegated) &&
			slices.Equal(key[:len(delegated)], delegated) {
			continue
		}

		return key
	}

	return nil
}
