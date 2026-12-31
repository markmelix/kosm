package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

type chartResolution struct {
	Repository string `json:"repository"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	SHA256     string `json:"sha256"`
}

func resolveCharts(ctx context.Context, declaration *stack, filename string) (
	map[string]chartResolution, func(), error,
) {
	prior, err := readLock(filename)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}

	dir, err := os.MkdirTemp("", "kosm-charts-")
	if err != nil {
		return nil, nil, fmt.Errorf("create chart directory: %w", err)
	}

	cleanup := func() { _ = os.RemoveAll(dir) }
	result := make(map[string]chartResolution)
	for index, component := range declaration.Modules {
		spec := moduleChart(component)
		if spec.Name == "" {
			continue
		}

		previous := prior.Charts[component.Name]
		if spec.SHA256 == "" && spec.selects(previous) {
			spec.SHA256 = previous.SHA256
		}

		archive, resolved, err := pullChart(ctx, dir, spec)
		if err != nil {
			cleanup()

			return nil, nil, fmt.Errorf("resolve %s chart: %w", component.Name, err)
		}

		result[component.Name] = resolved
		declaration.Modules[index].ChartArchive = archive
	}

	return result, cleanup, nil
}

func moduleChart(component module) chartResolution {
	if component.Argo != nil {
		return chartResolution{
			Repository: argoRepo, Name: argoCD,
			Version: component.Argo.ChartVersion, SHA256: component.Argo.ChartSHA256,
		}
	}

	if component.Identity != nil {
		return chartResolution{
			Repository: authentikRepo, Name: authentikComponent,
			Version: component.Identity.Version, SHA256: component.Identity.ChartSHA256,
		}
	}

	return chartResolution{}
}

func (chart chartResolution) selects(previous chartResolution) bool {
	return chart.Repository == previous.Repository &&
		chart.Name == previous.Name && chart.Version == previous.Version
}

func pullChart(
	ctx context.Context,
	dir string,
	chart chartResolution,
) (string, chartResolution, error) {
	if !argoChartVersion.MatchString(chart.Version) ||
		(chart.SHA256 != "" && !argoChartDigest.MatchString(chart.SHA256)) {
		return "", chart, errArgoPin
	}

	pull := exec.CommandContext(ctx, "helm")
	pull.Args = append(pull.Args, "pull", chart.Name, "--repo="+chart.Repository,
		"--version="+chart.Version, "--destination="+dir)

	_, err := command(pull, nil)
	if err != nil {
		return "", chart, err
	}

	filename := chart.Name + "-" + chart.Version + ".tgz"
	digest, err := chartArchiveDigest(dir, filename)
	if err != nil {
		return "", chart, err
	}

	if chart.SHA256 != "" && chart.SHA256 != digest {
		return "", chart, fmt.Errorf(
			"%w: expected %s, got %s",
			errChartArchiveDigest,
			chart.SHA256,
			digest,
		)
	}

	chart.SHA256 = digest

	return filepath.Join(dir, filename), chart, nil
}

func chartArchiveDigest(dir, filename string) (string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", fmt.Errorf("open chart directory: %w", err)
	}

	defer func() { _ = root.Close() }()

	file, err := root.Open(filename)
	if err != nil {
		return "", fmt.Errorf("open chart archive: %w", err)
	}

	defer func() { _ = file.Close() }()

	hash := sha256.New()
	_, err = io.Copy(hash, file)
	if err != nil {
		return "", fmt.Errorf("hash chart archive: %w", err)
	}

	return hex.EncodeToString(hash.Sum(nil)), nil
}
