package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/markmelix/kosm/internal/api"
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
	buildCtx, cancel := context.WithTimeout(ctx, remoteBuildTimeout)
	defer cancel()

	name := c.manifest.Service.Name
	_, _ = fmt.Fprintf(progress, "Building %s remotely\n", name)

	body, err := c.gitRequest(buildCtx, "/v1/builds/"+name)
	if err != nil {
		return "", err
	}

	defer func() { _ = body.Close() }()

	return readBuildStream(body, progress, name)
}

func (c cli) gitRequest(ctx context.Context, path string) (io.ReadCloser, error) {
	payload, err := json.Marshal(c.source)
	if err != nil {
		return nil, fmt.Errorf("encode Git source: %w", err)
	}

	return c.remote.request(
		ctx,
		http.MethodPost,
		path,
		"application/json",
		bytes.NewReader(payload),
	)
}

func readBuildStream(input io.Reader, progress io.Writer, name string) (string, error) {
	event, err := readBuildResult(input, progress)
	if err != nil {
		return "", err
	}

	if event.Type != api.BuildImage {
		return "", errBuildEvent
	}

	return validateBuiltImage(event.Value, name)
}

func readBuildResult(input io.Reader, progress io.Writer) (api.BuildEvent, error) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(nil, api.MaxBuildEventSize)

	for scanner.Scan() {
		var event api.BuildEvent

		err := json.Unmarshal(scanner.Bytes(), &event)
		if err != nil {
			return api.BuildEvent{}, fmt.Errorf("decode build event: %w", err)
		}

		switch event.Type {
		case api.BuildLog:
			_, _ = io.WriteString(progress, event.Value)
		case api.BuildImage, api.BuildRelease:
			return event, nil
		case api.BuildError:
			return api.BuildEvent{}, fmt.Errorf("%w: %s", errBuildRejected, event.Value)
		default:
			return api.BuildEvent{}, errBuildEvent
		}
	}

	err := scanner.Err()
	if err != nil {
		return api.BuildEvent{}, fmt.Errorf("read build stream: %w", err)
	}

	return api.BuildEvent{}, errBuildInterrupted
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
