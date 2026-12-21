package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/buildcontext"
)

var (
	errBuildInterrupted = errors.New("build stream closed before returning an image")
	errBuildRejected    = errors.New("remote build failed")
	errBuildEvent       = errors.New("invalid build event")
)

func (c cli) printBuiltImage(ctx context.Context, output, progress io.Writer) error {
	image, err := c.remoteBuild(ctx, progress)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(output, image)
	if err != nil {
		return fmt.Errorf("write built image: %w", err)
	}

	return nil
}

func (c cli) remoteBuild(ctx context.Context, progress io.Writer) (string, error) {
	err := checkDockerfile()
	if err != nil {
		return "", err
	}

	source, err := prepareBuildArchive()
	if err != nil {
		return "", err
	}

	defer func() { _ = os.Remove(source.Name()) }()
	defer func() { _ = source.Close() }()

	buildCtx, cancel := context.WithTimeout(ctx, remoteBuildTimeout)
	defer cancel()

	name := c.manifest.Service.Name
	_, _ = fmt.Fprintf(progress, "Building %s remotely\n", name)

	body, err := c.remote.request(
		buildCtx,
		http.MethodPost,
		"/v1/builds/"+name,
		"application/x-tar",
		source,
	)
	if err != nil {
		return "", err
	}

	defer func() { _ = body.Close() }()

	return readBuildStream(body, progress, name)
}

func prepareBuildArchive() (*os.File, error) {
	source, err := os.CreateTemp("", "kosm-context-*.tar")
	if err != nil {
		return nil, fmt.Errorf("create build context: %w", err)
	}

	err = writeBuildArchive(source)
	if err != nil {
		_ = source.Close()
		_ = os.Remove(source.Name())

		return nil, err
	}

	return source, nil
}

func writeBuildArchive(source *os.File) error {
	err := buildcontext.Write(source, ".")
	if err != nil {
		return fmt.Errorf("archive build context: %w", err)
	}

	_, err = source.Seek(0, io.SeekStart)
	if err != nil {
		return fmt.Errorf("rewind build context: %w", err)
	}

	return nil
}

func readBuildStream(input io.Reader, progress io.Writer, name string) (string, error) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(nil, api.MaxBuildEventSize)

	for scanner.Scan() {
		var event api.BuildEvent

		err := json.Unmarshal(scanner.Bytes(), &event)
		if err != nil {
			return "", fmt.Errorf("decode build event: %w", err)
		}

		switch event.Type {
		case api.BuildLog:
			_, _ = io.WriteString(progress, event.Value)
		case api.BuildImage:
			return validateBuiltImage(event.Value, name)
		case api.BuildError:
			return "", fmt.Errorf("%w: %s", errBuildRejected, event.Value)
		default:
			return "", errBuildEvent
		}
	}

	err := scanner.Err()
	if err != nil {
		return "", fmt.Errorf("read build stream: %w", err)
	}

	return "", errBuildInterrupted
}

func validateBuiltImage(image, name string) (string, error) {
	imagePath, _, _ := strings.Cut(image, "@")
	repository, found := strings.CutSuffix(imagePath, "/"+name)
	if !found || repository == "" || !api.ValidImage(image, repository, name) ||
		strings.ContainsAny(image, " \t\r\n") {
		return "", errBuildEvent
	}

	return image, nil
}
