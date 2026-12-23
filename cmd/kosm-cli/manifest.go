package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	manifestfile "github.com/markmelix/kosm/internal/manifest"
)

type manifest = manifestfile.Manifest

var errDockerfileType = errors.New("the Dockerfile must be a regular file")

func readManifest() (manifest, error) {
	return parseManifest("kosm.toml")
}

func parseManifest(path string) (manifest, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return manifest{}, fmt.Errorf("open manifest: %w", err)
	}

	defer func() { _ = file.Close() }()

	config, err := manifestfile.Parse(path, file)
	if err != nil {
		return config, fmt.Errorf("read manifest: %w", err)
	}

	return config, nil
}

func checkDockerfile() error {
	info, err := os.Stat("Dockerfile")
	if err != nil {
		return fmt.Errorf("check Dockerfile: %w", err)
	}

	if !info.Mode().IsRegular() {
		return errDockerfileType
	}

	return nil
}
