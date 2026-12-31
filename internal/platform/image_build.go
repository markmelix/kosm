package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

var errBuildImage = errors.New(
	"image build requires a committed build declaration and destination repository",
)

func BuildImage(ctx context.Context, root, name, prefix, output string) error {
	dir, err := os.MkdirTemp("", "kosm-image-build-")
	if err != nil {
		return fmt.Errorf("create build checkout: %w", err)
	}

	defer func() { _ = os.RemoveAll(dir) }()

	revision, err := checkoutBuildSource(ctx, root, dir)
	if err != nil {
		return err
	}

	result, err := buildImage(ctx, dir, name, prefix, revision)
	if err != nil {
		return err
	}

	data, err := json.Marshal(map[string]imageResult{name: result})
	if err != nil {
		return fmt.Errorf("encode image result: %w", err)
	}

	return replaceLock(output, append(data, '\n'))
}

func checkoutBuildSource(ctx context.Context, root, dir string) (string, error) {
	revision, err := gitRevision(ctx, root)
	if err != nil {
		return "", err
	}

	clone := exec.CommandContext(ctx, "git")
	clone.Args = append(clone.Args, "clone", "--quiet", "--no-checkout", "--", ".", dir)
	clone.Dir = root

	_, err = command(clone, nil)
	if err != nil {
		return "", err
	}

	checkout := exec.CommandContext(ctx, "git")
	checkout.Args = append(checkout.Args, "checkout", "--quiet", "--detach", revision)
	checkout.Dir = dir

	_, err = command(checkout, nil)
	if err != nil {
		return "", err
	}

	return revision, nil
}

func buildImage(ctx context.Context, dir, name, prefix, revision string) (imageResult, error) {
	var result imageResult

	config, err := readStack(filepath.Join(dir, manifestFile), prefix)
	if err != nil {
		return result, err
	}

	definition := config.Images[name]
	kind, repository, err := definition.source(prefix, name)
	if err != nil || kind != imageBuildSource || !validArtifactRepository(repository) {
		return result, errBuildImage
	}

	digest, err := runImageBuild(ctx, dir, *definition.Build, repository+":"+revision)
	if err != nil {
		return result, err
	}

	result = imageResult{Repository: repository, Digest: digest, Revision: revision, Tag: revision}
	if !validBuildResult(result, repository, revision) {
		return result, errImageResult
	}

	return result, nil
}

func runImageBuild(ctx context.Context, dir string, config imageBuild, tag string) (string, error) {
	if !filepath.IsLocal(config.Context) || !filepath.IsLocal(config.Dockerfile) {
		return "", errBuildImage
	}

	contextPath, err := checkoutPath(dir, config.Context)
	if err != nil {
		return "", err
	}

	dockerfile, err := checkoutPath(dir, config.Dockerfile)
	if err != nil {
		return "", err
	}

	metadata := filepath.Join(dir, ".kosm-build-result.json")
	build := exec.CommandContext(ctx, "docker")
	build.Args = append(build.Args, "buildx", "build", "--push", "--tag", tag,
		"--file", dockerfile, "--metadata-file", metadata, "--", contextPath)
	build.Stdout = os.Stderr
	build.Stderr = os.Stderr

	err = build.Run()
	if err != nil {
		return "", fmt.Errorf("build and publish image: %w", err)
	}

	data, err := readLockBytes(metadata)
	if err != nil {
		return "", err
	}

	var result map[string]json.RawMessage

	err = json.Unmarshal(data, &result)
	if err != nil {
		return "", fmt.Errorf("decode pushed build metadata: %w", err)
	}

	var digest string
	err = json.Unmarshal(result["containerimage.digest"], &digest)
	if err != nil {
		return "", fmt.Errorf("decode pushed image digest: %w", err)
	}

	return digest, nil
}
