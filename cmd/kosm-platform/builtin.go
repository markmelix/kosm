package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
)

//go:embed builtin
var builtinModules embed.FS

func isBuiltin(name string) bool {
	info, err := fs.Stat(builtinModules, "builtin/"+name)

	return err == nil && info.IsDir()
}

func renderBuiltin(ctx context.Context, name string) ([]byte, error) {
	module, err := fs.Sub(builtinModules, "builtin/"+name)
	if err != nil {
		return nil, fmt.Errorf("open built-in module: %w", err)
	}

	dir, err := os.MkdirTemp("", "kosm-module-")
	if err != nil {
		return nil, fmt.Errorf("create built-in module directory: %w", err)
	}

	defer func() { _ = os.RemoveAll(dir) }()

	err = os.CopyFS(dir, module)
	if err != nil {
		return nil, fmt.Errorf("write built-in module: %w", err)
	}

	return renderKustomize(ctx, dir)
}
