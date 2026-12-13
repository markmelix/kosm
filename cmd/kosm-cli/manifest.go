package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
	"github.com/markmelix/kosm/internal/api"
)

var errServiceName = errors.New(
	"service name must be an unreserved DNS label of up to 40 characters, starting with a lowercase letter",
)

type manifest struct {
	Postgres struct {
		Enabled   bool   `toml:"enabled"`
		Cluster   string `toml:"cluster"`
		Retention string `toml:"retention"`
	} `toml:"postgres"`
	Version int `toml:"version"`
	Service struct {
		Name string `toml:"name"`
		Port int    `toml:"port"`
	} `toml:"service"`
}

var errPostgres = errors.New("postgres requires a cluster name and a retain or delete policy")

func readManifest() (manifest, error) {
	return parseManifest("kosm.toml")
}

func parseManifest(file string) (manifest, error) {
	var config manifest

	metadata, err := toml.DecodeFile(file, &config)
	if err != nil {
		return config, err
	}
	if keys := metadata.Undecoded(); len(keys) != 0 {
		return config, fmt.Errorf("%s: unsupported field %s", file, keys[0])
	}
	if config.Version != 1 {
		return config, errors.New("Manifest version must be 1")
	}
	if !api.ValidName(config.Service.Name) {
		return config, errServiceName
	}
	if config.Service.Port < 1 || config.Service.Port > 65535 {
		return config, errors.New("Service port must be between 1 and 65535")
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

func checkDockerfile() error {
	info, err := os.Stat("Dockerfile")
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("Dockerfile must be a regular file")
	}
	return nil
}
