package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/markmelix/kosm/internal/api"
)

func (c cli) deploy(ctx context.Context, image string, timeout time.Duration) error {
	var service api.Service
	var err error
	if image == "" {
		buildCtx, cancel := context.WithTimeout(ctx, 11*time.Minute)
		defer cancel()

		service, err = c.remoteBuild(buildCtx)
	} else {
		release := api.ReleaseRequest{Spec: api.Spec{
			Postgres:  c.manifest.Postgres.Cluster,
			Retention: c.manifest.Postgres.Retention,
			Image:     image,
			Port:      c.manifest.Service.Port,
		}}
		service, err = c.applyRelease(ctx, release)
	}
	if err != nil {
		return err
	}

	return c.wait(ctx, service, timeout)
}

func (c cli) applyRelease(ctx context.Context, release api.ReleaseRequest) (api.Service, error) {
	requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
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
		return errors.New("No successful release to roll back to")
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
	rollback.PostgresPaused = rollback.PostgresPaused ||
		(target.Postgres == "" && current.Postgres != "")
	rollback.Postgres = current.Postgres
	rollback.Retention = current.Retention

	return rollback
}

func (c cli) wait(ctx context.Context, target api.Service, timeout time.Duration) error {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	previous := ""
	for {
		service, err := c.get(waitCtx)
		if waitCtx.Err() != nil {
			return fmt.Errorf(
				"stopped waiting for %s (%s): %w",
				target.Metadata.Name,
				previous,
				waitCtx.Err(),
			)
		}
		if err != nil {
			return err
		}
		if service.Metadata.Generation != target.Metadata.Generation ||
			service.Metadata.UID != target.Metadata.UID {
			return errors.New("Service changed while waiting for this release")
		}

		state := phase(service)
		message := state
		if state != "Pending" {
			message += ": " + service.Status.Message
		}
		if state == "Failed" {
			return errors.New(message)
		}
		if state == "Ready" {
			if err := checkEndpoint(waitCtx, service.Status.URL); err == nil {
				fmt.Println(service.Status.URL)
				return nil
			} else {
				message = "Waiting for endpoint: " + err.Error()
			}
		}

		if message != previous {
			fmt.Println(message)
			previous = message
		}

		select {
		case <-waitCtx.Done():
			return fmt.Errorf(
				"stopped waiting for %s (%s): %w",
				target.Metadata.Name,
				previous,
				waitCtx.Err(),
			)
		case <-ticker.C:
		}
	}
}

func checkEndpoint(ctx context.Context, address string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}

	client := http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()

	if response.StatusCode >= 200 && response.StatusCode < 400 {
		return nil
	}
	return fmt.Errorf("GET %s returned HTTP %d", address, response.StatusCode)
}
