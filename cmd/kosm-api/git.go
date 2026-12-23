package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/manifest"
)

const (
	buildTimeout       = 10 * time.Minute
	requestBodyTimeout = 15 * time.Second
	maxGitRequest      = 4096
)

var errMissingSnapshot = errors.New(
	"the committed project requires regular kosm.toml and Dockerfile files",
)

func (s server) deployGit(response http.ResponseWriter, request *http.Request) {
	s.withGitProject(
		response,
		request,
		func(ctx context.Context, dir string, config manifest.Manifest, source api.GitRequest) {
			s.deployProject(response, request.WithContext(ctx), dir, config, source)
		},
	)
}

func (s server) deployProject(
	response http.ResponseWriter,
	request *http.Request,
	dir string,
	config manifest.Manifest,
	source api.GitRequest,
) {
	ctx := request.Context()
	name := config.Service.Name
	current, err := s.lookup(ctx, name)
	if err != nil && !missingDomain(err) {
		kubeError(response, err)

		return
	}

	previousRepo := current.Spec.Source.Repository
	if previousRepo != "" && previousRepo != source.Repository {
		http.Error(
			response,
			"Service belongs to a different repository",
			http.StatusConflict,
		)

		return
	}

	spec := projectSpec(config, source.GitSource, releaseActor(request))
	_, spec.PrivateSource = s.github.repositories[source.Repository]

	if !s.allowed(spec) {
		http.Error(
			response,
			"Invalid or unavailable PostgreSQL target",
			http.StatusBadRequest,
		)

		return
	}

	release := api.ReleaseRequest{
		Spec:            spec,
		ResourceVersion: current.Metadata.ResourceVersion,
	}
	err = s.prepareReleaseDomain(ctx, request, &release, current)
	if err != nil {
		domainError(response, err)

		return
	}

	s.streamDeployment(response, ctx, dir, name, release, current)
}

func (s server) streamDeployment(
	response http.ResponseWriter, ctx context.Context, dir, name string,
	release api.ReleaseRequest, current api.Service,
) {
	stream, err := startBuildStream(response)
	if err != nil {
		return
	}

	release.Image, err = s.sourceImage(ctx, dir, name, release.Source, stream)
	if err != nil {
		log.Printf("Build for %s: %v", name, err)
		_ = stream.send(api.BuildError, buildFailure)

		return
	}

	create := current.Metadata.UID == ""
	service, err := s.writeDomainAwareRelease(ctx, name, release, current, create)
	if err != nil {
		log.Printf("Deploy %s: %v", name, err)
		_ = stream.send(
			api.BuildError,
			"Could not apply the release. Check service status and retry.",
		)

		return
	}

	_ = stream.sendEvent(api.BuildEvent{Type: api.BuildRelease, Value: "", Service: &service})
}

func projectSpec(config manifest.Manifest, source api.GitSource, actor string) api.Spec {
	return api.Spec{
		Source:           source,
		Actor:            actor,
		PrivateSource:    false,
		DomainRetirement: api.DomainRetirement{},
		Domain:           config.Service.Domain,
		PostgresPaused:   false,
		Postgres:         config.Postgres.Cluster,
		Retention:        config.Postgres.Retention,
		Image:            "",
		Port:             config.Service.Port,
	}
}

func (s server) buildArtifact(response http.ResponseWriter, request *http.Request) {
	s.withGitProject(
		response,
		request,
		func(ctx context.Context, dir string, config manifest.Manifest, source api.GitRequest) {
			current, err := s.lookup(ctx, config.Service.Name)
			if err != nil && !missingDomain(err) {
				kubeError(response, err)

				return
			}

			if current.Spec.Source.Repository != "" &&
				current.Spec.Source.Repository != source.Repository {
				http.Error(
					response,
					"Service belongs to a different repository",
					http.StatusConflict,
				)

				return
			}

			streamArtifact(response, config.Service.Name, func(output io.Writer) (string, error) {
				return s.sourceImage(ctx, dir, config.Service.Name, source.GitSource, output)
			})
		},
	)
}

func (s server) withGitProject(
	response http.ResponseWriter, request *http.Request,
	action func(context.Context, string, manifest.Manifest, api.GitRequest),
) {
	var source api.GitRequest
	if !decodeProjectRequest(response, request, &source) {
		return
	}

	source.Repository = strings.ToLower(source.Repository)
	if !api.ValidRepository(source.Repository) || !api.ValidCommit(source.Commit) ||
		!api.ValidBranch(source.Branch) || !validProjectDirectory(source.Directory) {
		http.Error(
			response,
			"Provide a GitHub repository, remote branch, full commit SHA and valid project directory",
			http.StatusBadRequest,
		)

		return
	}

	select {
	case s.builds <- struct{}{}:
		defer func() { <-s.builds }()
	default:
		http.Error(
			response,
			"A build is already running. Retry shortly",
			http.StatusTooManyRequests,
		)

		return
	}

	dir, err := os.MkdirTemp("", "kosm-git-")
	if err != nil {
		http.Error(response, "Build storage is unavailable", http.StatusInternalServerError)

		return
	}

	defer func() { _ = os.RemoveAll(dir) }()

	ctx, cancel := context.WithTimeout(request.Context(), buildTimeout)
	defer cancel()

	config, valid := s.checkoutProject(ctx, response, request, dir, source)
	if !valid {
		return
	}

	action(ctx, dir, config, source)
}

func (s server) checkoutProject(
	ctx context.Context,
	response http.ResponseWriter,
	request *http.Request,
	dir string,
	source api.GitRequest,
) (manifest.Manifest, bool) {
	root := filepath.Join(dir, "source")
	err := s.github.checkout(ctx, source, releaseActor(request), root)
	if err != nil {
		s.github.writeGitError(response, err)

		return manifest.Manifest{}, false
	}

	project := filepath.Join(root, filepath.FromSlash(source.Directory))
	config, err := readProject(project)
	if err != nil {
		http.Error(response, err.Error(), http.StatusBadRequest)

		return manifest.Manifest{}, false
	}

	if config.Service.Name != request.PathValue("name") {
		http.Error(
			response,
			"Requested service must match the committed manifest",
			http.StatusBadRequest,
		)

		return manifest.Manifest{}, false
	}

	err = os.Rename(project, filepath.Join(dir, "context"))
	if err != nil {
		http.Error(response, "Prepare build context", http.StatusInternalServerError)

		return manifest.Manifest{}, false
	}

	return config, true
}

func decodeProjectRequest(response http.ResponseWriter, request *http.Request, input any) bool {
	_ = http.NewResponseController(response).SetReadDeadline(time.Now().Add(requestBodyTimeout))
	parser := json.NewDecoder(http.MaxBytesReader(response, request.Body, maxGitRequest))
	parser.DisallowUnknownFields()
	err := parser.Decode(input)
	if err != nil || !errors.Is(parser.Decode(new(any)), io.EOF) {
		http.Error(response, "Invalid request", http.StatusBadRequest)

		return false
	}

	return true
}

func validProjectDirectory(directory string) bool {
	return directory == "" || (len(directory) <= 255 && directory != "." &&
		path.Clean(directory) == directory && filepath.IsLocal(directory) &&
		!strings.Contains(directory, "\\"))
}

func (g *githubSource) writeGitError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errRepositoryAccess):
		http.Error(response, g.repositoryAccessMessage(), http.StatusForbidden)
	case errors.Is(err, errGitHubRateLimit):
		http.Error(response, err.Error(), http.StatusTooManyRequests)

	case errors.Is(err, errCommitNotPushed):
		http.Error(response, err.Error(), http.StatusConflict)
	default:
		log.Printf("Git checkout failed: %v", err)
		http.Error(
			response,
			"Could not retrieve the committed source from GitHub",
			http.StatusBadGateway,
		)
	}
}

func readProject(project string) (manifest.Manifest, error) {
	dockerfile, err := os.Stat(filepath.Join(project, "Dockerfile"))
	if err != nil || !dockerfile.Mode().IsRegular() {
		return manifest.Manifest{}, errMissingSnapshot
	}

	file, err := os.Open(filepath.Clean(filepath.Join(project, "kosm.toml")))
	if err != nil {
		return manifest.Manifest{}, errMissingSnapshot
	}

	defer func() { _ = file.Close() }()

	config, err := manifest.Parse("kosm.toml", file)
	if err != nil {
		return config, fmt.Errorf("read committed manifest: %w", err)
	}

	return config, nil
}

func (s server) rollbackRelease(response http.ResponseWriter, request *http.Request) {
	var options api.RollbackRequest
	if !decodeProjectRequest(response, request, &options) {
		return
	}

	if options.Commit != "" && !api.ValidCommit(options.Commit) ||
		options.Commit != "" && options.ReleaseID != 0 {
		http.Error(response, "Select a release ID or full commit SHA", http.StatusBadRequest)

		return
	}

	service, err := s.lookup(request.Context(), request.PathValue("name"))
	if err != nil {
		kubeError(response, err)

		return
	}

	if options.ResourceVersion != "" &&
		options.ResourceVersion != service.Metadata.ResourceVersion {
		http.Error(
			response,
			"Service changed. Refresh release history and retry",
			http.StatusConflict,
		)

		return
	}

	target, found := rollbackTarget(service, options)
	if !found {
		http.Error(response, "No matching successful release to roll back to", http.StatusNotFound)

		return
	}

	actor := releaseActor(request)
	if !s.github.canDeploy(target.Source.Repository, actor, target.PrivateSource) {
		http.Error(response, s.github.repositoryAccessMessage(), http.StatusForbidden)

		return
	}

	spec := api.RollbackSpec(target, service.Spec)
	spec.Actor = actor
	release := api.ReleaseRequest{Spec: spec, ResourceVersion: service.Metadata.ResourceVersion}

	s.apply(response, request, release)
}

func rollbackTarget(service api.Service, options api.RollbackRequest) (api.Spec, bool) {
	for _, release := range service.Status.History {
		if release.Phase != "Ready" || !matchesRollback(service, release, options) {
			continue
		}

		return release.Spec, true
	}

	if options.Commit == "" && options.ReleaseID == 0 && len(service.Status.History) == 0 {
		target := service.Status.Current
		if target != nil && *target == service.Spec {
			target = service.Status.Previous
		}

		if target != nil {
			return *target, true
		}
	}

	return api.Spec{}, false
}

func matchesRollback(
	service api.Service,
	release api.ReleaseRecord,
	options api.RollbackRequest,
) bool {
	switch {
	case options.ReleaseID != 0:
		return release.ID == options.ReleaseID
	case options.Commit != "":
		return release.Spec.Source.Commit == options.Commit
	default:
		return release.ID < service.Metadata.Generation
	}
}

func releaseActor(request *http.Request) string {
	actor, _ := request.Context().Value(domainSubject{}).(string)

	return actor
}
