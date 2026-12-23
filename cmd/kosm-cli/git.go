package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"

	"github.com/markmelix/kosm/internal/api"
	manifestfile "github.com/markmelix/kosm/internal/manifest"
)

var (
	errDirtyCheckout = errors.New("commit or remove local changes before deploying")
	errNoUpstream    = errors.New("configure and push the current branch with git push -u")
	errGitHubRemote  = errors.New("the upstream must point to a GitHub repository")
	errCommitSHA     = errors.New("use a full 40-character commit SHA")
)

func gitProject(ctx context.Context, selected string) (api.GitRequest, manifest, error) {
	source, err := gitSource(ctx, selected)
	if err != nil {
		return source, manifest{}, err
	}

	path := "kosm.toml"
	if source.Directory != "" {
		path = source.Directory + "/" + path
	}

	data, err := gitOutput(ctx, "show", source.Commit+":"+path)
	if err != nil {
		return source, manifest{}, fmt.Errorf(
			"read committed manifest; fetch the requested commit if necessary: %w",
			err,
		)
	}

	config, err := manifestfile.Parse(path, strings.NewReader(data))
	if err != nil {
		return source, config, fmt.Errorf("read committed manifest: %w", err)
	}

	return source, config, nil
}

func gitSource(ctx context.Context, selected string) (api.GitRequest, error) {
	var source api.GitRequest
	status, err := gitOutput(ctx, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return source, err
	}

	if status != "" {
		return source, errDirtyCheckout
	}

	upstream, err := gitUpstream(ctx)
	if err != nil {
		return source, err
	}

	source.Repository, source.Branch = upstream.Repository, upstream.Branch
	source.Directory, err = gitOutput(ctx, "rev-parse", "--show-prefix")
	if err != nil {
		return source, err
	}

	source.Directory = strings.TrimSuffix(source.Directory, "/")
	source.Commit = selected
	if source.Commit == "" {
		source.Commit, err = gitOutput(ctx, "rev-parse", "HEAD")
		if err != nil {
			return source, err
		}
	}

	if !api.ValidCommit(source.Commit) {
		return source, errCommitSHA
	}

	return source, nil
}

func gitUpstream(ctx context.Context) (api.GitRequest, error) {
	var source api.GitRequest
	ref, err := gitOutput(ctx, "symbolic-ref", "HEAD")
	if err != nil {
		return source, errNoUpstream
	}

	input, err := gitOutput(
		ctx,
		"for-each-ref",
		"--format=%(upstream:remotename)%09%(upstream:remoteref)",
		ref,
	)
	if err != nil {
		return source, err
	}

	remote, branch, _ := strings.Cut(input, "\t")
	source.Branch, _ = strings.CutPrefix(branch, "refs/heads/")
	if remote == "" || remote == "." || branch == source.Branch || !api.ValidBranch(source.Branch) {
		return source, errNoUpstream
	}

	address, err := gitOutput(ctx, "remote", "get-url", "--push", remote)
	if err != nil {
		return source, err
	}

	source.Repository, err = githubRepositoryName(address)

	return source, err
}

func githubRepositoryName(address string) (string, error) {
	path, short := strings.CutPrefix(address, "git@github.com:")
	if !short {
		endpoint, err := url.Parse(address)
		if err != nil || endpoint.Host != "github.com" ||
			(endpoint.Scheme != "https" && endpoint.Scheme != "ssh") ||
			endpoint.RawQuery != "" || endpoint.Fragment != "" {
			return "", errGitHubRemote
		}

		path = strings.TrimPrefix(endpoint.Path, "/")
	}

	path = strings.ToLower(strings.TrimSuffix(path, ".git"))
	if !api.ValidRepository(path) {
		return "", errGitHubRemote
	}

	return path, nil
}

func gitOutput(ctx context.Context, args ...string) (string, error) {
	command := exec.CommandContext(ctx, "git")
	command.Args = append(command.Args, args...)

	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}

	return strings.TrimRight(string(output), "\r\n"), nil
}
