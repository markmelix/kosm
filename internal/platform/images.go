package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

var (
	errImageDeclaration = errors.New(
		"image requires exactly one build, ci or oci source and a valid repository",
	)
	errImageResult  = errors.New("missing or incompatible image result")
	imageTag        = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	errImageBinding = errors.New("invalid or unused named image binding")
)

const artifactMarkerPrefix = "kosm.invalid/artifact/"

const (
	imageBuildSource = "build"
	imageOCISource   = "oci"
	sha256HexLength  = 64
)

type imageDefinition struct {
	Repository string      `toml:"repository"`
	Registry   string      `toml:"registry"`
	Build      *imageBuild `toml:"build"`
	CI         *imageCI    `toml:"ci"`
	OCI        *imageOCI   `toml:"oci"`
}

type imageBuild struct {
	Context    string `toml:"context"`
	Dockerfile string `toml:"dockerfile"`
}

type imageCI struct {
	Repository string `toml:"repository"`
}

type imageOCI struct {
	Repository string `toml:"repository"`
	Tag        string `toml:"tag"`
	Digest     string `toml:"digest"`
}

type imageResult struct {
	Repository string `json:"repository"`
	Digest     string `json:"digest"`
	Revision   string `json:"revision,omitempty"`
	Tag        string `json:"tag,omitempty"`
}

type artifactResolution struct {
	Source   string      `json:"source"`
	Selector string      `json:"selector,omitempty"`
	Result   imageResult `json:"result"`
}

type imageSelection struct {
	Literal string
	From    string
}

func (selection *imageSelection) UnmarshalTOML(raw any) error {
	switch value := raw.(type) {
	case string:
		selection.Literal = value

		return nil
	case map[string]any:
		name, _ := value["from"].(string)
		if len(value) == 1 && helmReleaseName.MatchString(name) {
			selection.From = name

			return nil
		}
	}

	return errImageBinding
}

func artifactMarker(name string) string {
	return artifactMarkerPrefix + name + "@sha256:" + strings.Repeat("0", sha256HexLength)
}

func (result imageResult) reference() string {
	return result.Repository + "@" + result.Digest
}

func validArtifactRepository(repository string) bool {
	return !strings.Contains(repository, "@") &&
		!strings.Contains(repository[strings.LastIndex(repository, "/")+1:], ":") &&
		imageRef.MatchString(repository+"@sha256:"+strings.Repeat("0", sha256HexLength)) &&
		strings.Contains(repository, "/") && !strings.Contains(repository, "//")
}

func (definition imageDefinition) source(defaultPrefix, name string) (string, string, error) {
	if definition.Build != nil && definition.CI == nil && definition.OCI == nil {
		repository, err := definition.buildRepository(defaultPrefix, name)

		return imageBuildSource, repository, err
	}

	if definition.Build != nil || definition.Repository != "" || definition.Registry != "" {
		return "", "", errImageDeclaration
	}

	switch {
	case definition.CI != nil && definition.OCI == nil:
		return "ci", definition.CI.Repository, nil
	case definition.OCI != nil && definition.CI == nil:
		return imageOCISource, definition.OCI.Repository, nil
	default:
		return "", "", errImageDeclaration
	}
}

func (definition imageDefinition) buildRepository(defaultPrefix, name string) (string, error) {
	if definition.Registry != "" {
		if definition.Repository == "" || strings.ContainsAny(definition.Registry, "/@") {
			return "", errImageDeclaration
		}

		return definition.Registry + "/" + definition.Repository, nil
	}

	if definition.Repository == "" && defaultPrefix != "" {
		return strings.TrimSuffix(defaultPrefix, "/") + "/" + name, nil
	}

	return definition.Repository, nil
}

func resolveArtifacts(
	ctx context.Context,
	root string,
	config stack,
	prior lockedPlan,
	options CompileOptions,
) (map[string]artifactResolution, error) {
	results, err := readImageResults(options.ResultsFile)
	if err != nil {
		return nil, err
	}

	revision := options.SourceRevision
	if len(results) != 0 && revision == "" {
		revision, err = gitRevision(ctx, root)
		if err != nil {
			return nil, err
		}
	}

	resolved := make(map[string]artifactResolution)
	for _, name := range slices.Sorted(maps.Keys(config.Images)) {
		definition := config.Images[name]
		current, err := resolveArtifact(
			ctx,
			definition,
			name,
			prior.Artifacts[name],
			results[name],
			revision,
			options,
		)
		if err != nil {
			return nil, fmt.Errorf("resolve image %s: %w", name, err)
		}

		resolved[name] = current
		delete(results, name)
	}

	if len(results) != 0 {
		return nil, errImageResult
	}

	return resolved, nil
}

func resolveArtifact(
	ctx context.Context, definition imageDefinition, name string, prior artifactResolution,
	incoming imageResult, revision string, options CompileOptions,
) (artifactResolution, error) {
	kind, repository, err := definition.source(options.ImagePrefix, name)
	if err != nil || !helmReleaseName.MatchString(name) || !validArtifactRepository(repository) {
		return artifactResolution{}, errImageDeclaration
	}

	if kind == imageOCISource {
		if incoming != (imageResult{}) {
			return artifactResolution{}, errImageResult
		}

		return resolveOCIArtifact(
			ctx,
			*definition.OCI,
			prior,
			options.Refresh || options.RefreshComponent == name,
		)
	}

	if incoming == (imageResult{}) && prior.Source == kind &&
		prior.Result.Repository == repository &&
		!options.Refresh &&
		options.RefreshComponent != name {
		incoming = prior.Result
		revision = incoming.Revision
	}

	if !validBuildResult(incoming, repository, revision) {
		return artifactResolution{}, errImageResult
	}

	return artifactResolution{Source: kind, Selector: "", Result: incoming}, nil
}

func validBuildResult(result imageResult, repository, revision string) bool {
	return gitCommit.MatchString(revision) && result.Revision == revision &&
		result.Repository == repository && isPinnedImage(result.reference()) &&
		(result.Tag == "" || imageTag.MatchString(result.Tag))
}

func resolveOCIArtifact(
	ctx context.Context, definition imageOCI, prior artifactResolution, refresh bool,
) (artifactResolution, error) {
	var result artifactResolution
	result.Source = imageOCISource
	result.Result.Repository = definition.Repository
	result.Selector = definition.Tag
	if definition.Digest != "" {
		if !isPinnedImage(definition.Repository + "@" + definition.Digest) {
			return result, errImageDigest
		}

		result.Result.Digest = definition.Digest

		return result, nil
	}

	if !imageTag.MatchString(definition.Tag) {
		return result, errImageDeclaration
	}

	if !refresh && prior.Source == result.Source && prior.Selector == definition.Tag &&
		prior.Result.Repository == definition.Repository && isPinnedImage(prior.Result.reference()) {
		return prior, nil
	}

	ref := definition.Repository + ":" + definition.Tag
	pinned, err := resolveImage(ctx, ref, make(map[string]string), nil)
	if err != nil {
		return result, err
	}

	_, result.Result.Digest, _ = strings.Cut(pinned, "@")

	return result, nil
}

func readImageResults(filename string) (map[string]imageResult, error) {
	if filename == "" {
		return map[string]imageResult{}, nil
	}

	data, err := readLockBytes(filename)
	if err != nil {
		return nil, err
	}

	var results map[string]imageResult
	err = json.Unmarshal(data, &results)
	if err != nil {
		return nil, fmt.Errorf("decode image results: %w", err)
	}

	return results, nil
}

func gitRevision(ctx context.Context, root string) (string, error) {
	git := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	git.Dir = root

	data, err := command(git, nil)
	if err != nil {
		return "", err
	}

	return strings.TrimSpace(string(data)), nil
}
