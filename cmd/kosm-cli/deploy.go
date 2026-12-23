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
	errNoRollback     = errors.New("no successful release to roll back to")
	errReleaseChanged = errors.New("service changed while waiting for this release")
	errRolloutFailed  = errors.New("Failed")
	errEndpointStatus = errors.New("unexpected endpoint status")
)

func (c cli) deploy(ctx context.Context, image string, timeout time.Duration) error {
	if c.manifest.Service.Domain != "" {
		err := c.prepareDomain(ctx, timeout)
		if err != nil {
			return err
		}
	}

	if image == "" {
		built, err := c.remoteBuild(ctx, os.Stderr)
		if err != nil {
			return err
		}

		image = built
		_, _ = fmt.Fprintf(os.Stderr, "Built image: %s\n", image)
	}

	service, err := c.applyRelease(ctx, c.release(image))
	if err != nil {
		return err
	}

	return c.wait(ctx, service, timeout)
}

func (c cli) release(image string) api.ReleaseRequest {
	return api.ReleaseRequest{
		ResourceVersion: "",
		Spec: api.Spec{
			DomainRetirement: api.DomainRetirement{},
			Domain:           c.manifest.Service.Domain,
			PostgresPaused:   false,
			Postgres:         c.manifest.Postgres.Cluster,
			Retention:        c.manifest.Postgres.Retention,
			Image:            image,
			Port:             c.manifest.Service.Port,
		},
	}
}

func (c cli) applyRelease(ctx context.Context, release api.ReleaseRequest) (api.Service, error) {
	requestCtx, cancel := context.WithTimeout(ctx, serviceRequestTimeout)
	defer cancel()

	var service api.Service
	err := c.remote.json(requestCtx, http.MethodPut, c.remotePath(), release, &service)

	return service, err
}

func (c cli) rollback(ctx context.Context, service api.Service, timeout time.Duration) error {
	target := service.Status.Current
	if target != nil && *target == service.Spec {
		target = service.Status.Previous
	}

	if target == nil {
		return errNoRollback
	}

	release := api.ReleaseRequest{
		Spec:            rollbackSpec(*target, service.Spec),
		ResourceVersion: service.Metadata.ResourceVersion,
	}
	applied, err := c.applyRelease(ctx, release)
	if err != nil {
		return err
	}

	return c.wait(ctx, applied, timeout)
}

func rollbackSpec(target, current api.Spec) api.Spec {
	rollback := target
	rollback.Domain = current.Domain
	rollback.PostgresPaused = rollback.PostgresPaused ||
		(target.Postgres == "" && current.Postgres != "")
	rollback.Postgres = current.Postgres
	rollback.Retention = current.Retention

	return rollback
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
