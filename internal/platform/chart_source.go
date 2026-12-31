package platform

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	gitCommit      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	errChartSource = errors.New(
		"external chart source requires a public HTTPS repository and a full Git commit",
	)
)

const quietGit = "--quiet"

type chartSource struct {
	Repository  string `json:"repository"            toml:"repository"`
	Commit      string `json:"commit"                toml:"commit"`
	Ref         string `json:"ref,omitempty"         toml:"ref"`
	Declaration string `json:"declaration,omitempty" toml:"declaration"`
	Component   string `json:"component,omitempty"   toml:"component"`
}

func (source chartSource) valid() bool {
	if source.Repository == "" {
		return source == (chartSource{})
	}

	repo, err := url.Parse(source.Repository)

	return err == nil && repo.Scheme == "https" && repo.Hostname() != "" &&
		repo.User == nil && repo.RawQuery == "" && repo.Fragment == "" &&
		((gitCommit.MatchString(source.Commit) && source.Ref == "") ||
			(source.Commit == "" && validSourceRef(source.Ref))) &&
		((source.Declaration == "" && source.Component == "") ||
			(filepath.IsLocal(source.Declaration) && helmReleaseName.MatchString(source.Component)))
}

func validSourceRef(ref string) bool {
	return strings.HasPrefix(ref, "refs/heads/")
}

func (source chartSource) resolve(ctx context.Context, previous chartSource) (chartSource, error) {
	if source.Ref == "" {
		return source, nil
	}

	if source.Repository == previous.Repository && source.Ref == previous.Ref &&
		gitCommit.MatchString(previous.Commit) {
		source.Commit = previous.Commit

		return source, nil
	}

	git := exec.CommandContext(ctx, "git")
	git.Args = append(git.Args, "ls-remote", "--refs", "--", source.Repository, source.Ref)
	output, err := command(git, nil)
	if err != nil {
		return source, err
	}

	fields := strings.Fields(string(output))
	if len(fields) != 2 || fields[1] != source.Ref || !gitCommit.MatchString(fields[0]) {
		return source, errChartSource
	}

	source.Commit = fields[0]

	return source, nil
}

func renderChartSource(ctx context.Context, dir string, module module) ([]byte, error) {
	if module.Source.Repository == "" {
		return renderChart(ctx, dir, module)
	}

	if !gitCommit.MatchString(module.Source.Commit) {
		return nil, errChartSource
	}

	checkout, err := os.MkdirTemp("", "kosm-chart-")
	if err != nil {
		return nil, fmt.Errorf("create chart checkout: %w", err)
	}

	defer func() { _ = os.RemoveAll(checkout) }()

	err = module.Source.checkout(ctx, checkout)
	if err != nil {
		return nil, err
	}

	if module.Source.Declaration != "" {
		module, err = externalChartModule(checkout, module)
		if err != nil {
			return nil, err
		}
	}

	return renderChart(ctx, checkout, module)
}

func externalChartModule(dir string, parent module) (module, error) {
	declaration, err := checkoutPath(dir, parent.Source.Declaration)
	if err != nil {
		return module{}, err
	}

	source, err := readStack(declaration, "")
	if err != nil {
		return module{}, err
	}

	for _, component := range source.Modules {
		if component.Name == parent.Source.Component && component.Chart != "" &&
			component.Source.Repository == "" && component.Namespace == parent.Namespace &&
			(component.InlineSettings || component.ChartSettings == nil) {
			component.Name = parent.Name
			if len(parent.ArtifactBindings) > 0 {
				component.ArtifactBindings = parent.ArtifactBindings
			}

			return component, nil
		}
	}

	return module{}, errChartSource
}

func (source chartSource) checkout(ctx context.Context, dir string) error {
	operations := [][]string{
		{"init", quietGit},
		{"fetch", quietGit, "--no-tags", "--depth=1", "--", source.Repository, source.Commit},
		{"checkout", quietGit, "--detach", "FETCH_HEAD"},
		{"rev-parse", "HEAD"},
	}

	var revision []byte
	for _, args := range operations {
		git := exec.CommandContext(ctx, "git")
		git.Args = append(git.Args, args...)
		git.Dir = dir
		git.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")

		var err error
		revision, err = command(git, nil)
		if err != nil {
			return err
		}
	}

	if strings.TrimSpace(string(revision)) != source.Commit {
		return errStackRevision
	}

	return nil
}
