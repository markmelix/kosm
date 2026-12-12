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
	Version int `toml:"version"`
	Service struct {
		Name string `toml:"name"`
		Port int    `toml:"port"`
	} `toml:"service"`
}

func readManifest() (manifest, error) {
	var config manifest
	file := "kosm.toml"
	if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
		file = "app.toml"
	}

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
