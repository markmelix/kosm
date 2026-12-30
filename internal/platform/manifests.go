package platform

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

var errEmptyManifests = errors.New("manifest source must contain regular YAML files")

func readManifests(dir, source string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open checkout: %w", err)
	}

	defer func() { _ = root.Close() }()

	var rendered bytes.Buffer

	err = fs.WalkDir(
		root.FS(),
		filepath.ToSlash(filepath.Clean(source)),
		func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if entry.IsDir() || !isYAML(path) {
				return nil
			}

			if !entry.Type().IsRegular() {
				return fmt.Errorf("%s: %w", path, errEmptyManifests)
			}

			data, err := fs.ReadFile(root.FS(), path)
			if err != nil {
				return fmt.Errorf("read manifest: %w", err)
			}

			rendered.Write(data)
			rendered.WriteString("\n---\n")

			return nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("read manifest source: %w", err)
	}

	if rendered.Len() == 0 {
		return nil, errEmptyManifests
	}

	return rendered.Bytes(), nil
}

func isYAML(path string) bool {
	extension := filepath.Ext(path)

	return extension == ".yaml" || extension == ".yml"
}

func readManifestGlob(dir, pattern string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open manifest glob: %w", err)
	}

	defer func() { _ = root.Close() }()

	matches, err := fs.Glob(root.FS(), pattern)
	if err != nil {
		return nil, fmt.Errorf("match manifest glob: %w", err)
	}

	var rendered bytes.Buffer
	for _, file := range matches {
		if !isYAML(file) {
			continue
		}

		entry, err := fs.Stat(root.FS(), file)
		if err != nil {
			return nil, fmt.Errorf("stat manifest glob match: %w", err)
		}
		if !entry.Mode().IsRegular() {
			continue
		}

		data, err := readManifests(dir, file)
		if err != nil {
			return nil, err
		}

		rendered.Write(data)
	}

	if rendered.Len() == 0 {
		return nil, errEmptyManifests
	}

	return rendered.Bytes(), nil
}
