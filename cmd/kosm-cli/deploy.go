package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/markmelix/kosm/internal/api"
)

const (
	remoteBuildTimeout  = 11 * time.Minute
	rolloutPollInterval = 2 * time.Second
	endpointTimeout     = 5 * time.Second
)

var (
	errReleaseChanged = errors.New("service changed while waiting for this release")
	errRolloutFailed  = errors.New("Failed")
	errEndpointStatus = errors.New("unexpected endpoint status")
)

func (c cli) deploy(ctx context.Context, timeout time.Duration) error {
	if c.manifest.Service.Domain != "" {
		err := c.prepareDomain(ctx, timeout)
		if err != nil {
			return err
		}
	}

	_, _ = fmt.Fprintf(os.Stderr, "Deploying %s from %s@%s\n",
		c.manifest.Service.Name, c.source.Repository, c.source.Commit)
	buildCtx, cancel := context.WithTimeout(ctx, remoteBuildTimeout)
	defer cancel()

	body, err := c.gitRequest(buildCtx, c.remotePath()+"/deploy")
	if err != nil {
		return err
	}

	defer func() { _ = body.Close() }()

	event, err := readBuildResult(body, os.Stderr)
	if err != nil {
		return err
	}

	if event.Type != api.BuildRelease || event.Service == nil {
		return errBuildEvent
	}

	_, _ = fmt.Fprintf(os.Stderr, "Release image: %s\n", event.Service.Spec.Image)

	return c.wait(ctx, *event.Service, timeout)
}

func (c cli) rollback(
	ctx context.Context,
	service api.Service,
	commit string,
	timeout time.Duration,
) error {
	options := api.RollbackRequest{
		ReleaseID:       0,
		Commit:          commit,
		ResourceVersion: service.Metadata.ResourceVersion,
	}
	applied, err := requestRollback(ctx, c.remote, service.Metadata.Name, options)
	if err != nil {
		return err
	}

	return c.wait(ctx, applied, timeout)
}

func requestRollback(
	ctx context.Context,
	remote remoteClient,
	name string,
	options api.RollbackRequest,
) (api.Service, error) {
	request, cancel := context.WithTimeout(ctx, serviceRequestTimeout)
	defer cancel()

	var service api.Service
	err := remote.json(
		request,
		http.MethodPost,
		api.ServicesPath+"/"+name+"/rollback",
		options,
		&service,
	)

	return service, err
}

func (c cli) wait(ctx context.Context, target api.Service, timeout time.Duration) error {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(rolloutPollInterval)
	defer ticker.Stop()

	previous := ""

	for {
		service, err := c.get(waitCtx)
		if waitCtx.Err() != nil {
			return rolloutWaitError(target.Metadata.Name, previous, waitCtx.Err())
		}

		if err != nil {
			return err
		}

		if service.Metadata.Generation != target.Metadata.Generation ||
			service.Metadata.UID != target.Metadata.UID {
			return errReleaseChanged
		}

		state := service.Phase()
		message := state
		if state != "Pending" {
			message += ": " + service.Status.Message
		}

		if state == "Failed" {
			return fmt.Errorf("%w: %s", errRolloutFailed, service.Status.Message)
		}

		if state == "Ready" {
			err := checkEndpoint(waitCtx, service.Status.URL)
			if err == nil {
				_, _ = fmt.Fprintln(os.Stdout, service.Status.URL)

				return nil
			}

			message = "Waiting for endpoint: " + err.Error()
		}

		if message != previous {
			_, _ = fmt.Fprintln(os.Stdout, message)
			previous = message
		}

		select {
		case <-waitCtx.Done():
			return rolloutWaitError(target.Metadata.Name, previous, waitCtx.Err())
		case <-ticker.C:
		}
	}
}

func rolloutWaitError(name, previous string, cause error) error {
	return fmt.Errorf("stopped waiting for %s (%s): %w", name, previous, cause)
}

func checkEndpoint(ctx context.Context, address string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fmt.Errorf("create endpoint request: %w", err)
	}

	client := http.Client{
		Transport:     nil,
		Jar:           nil,
		Timeout:       endpointTimeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("check endpoint: %w", err)
	}

	_ = response.Body.Close()

	if response.StatusCode >= 200 && response.StatusCode < 400 {
		return nil
	}

	return fmt.Errorf(
		"%w: GET %s returned HTTP %d",
		errEndpointStatus,
		address,
		response.StatusCode,
	)
}
