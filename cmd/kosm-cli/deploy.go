package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"time"

	"github.com/markmelix/kosm/internal/api"
)

func (c cli) deploy(ctx context.Context, image string, timeout time.Duration) error {
	if image == "" && c.remote != nil {
		buildCtx, cancel := context.WithTimeout(ctx, 11*time.Minute)
		defer cancel()
		service, err := c.remoteBuild(buildCtx)
		if err != nil {
			return err
		}
		return c.wait(ctx, service, timeout)
	}
	if image == "" {
		var err error
		image, err = c.build(ctx)
		if err != nil {
			return err
		}
	}

	name := c.manifest.Service.Name
	if c.remote == nil && !api.ValidImage(image, c.registry, name) {
		return fmt.Errorf("Use an image in %s/%s pinned by SHA-256 digest", c.registry, name)
	}

	metadata := api.Metadata{Name: name}
	spec := api.Spec{
		PostgresPaused: false,
		Postgres:       c.manifest.Postgres.Cluster,
		Retention:      c.manifest.Postgres.Retention,
		Image:          image,
		Port:           c.manifest.Service.Port,
	}
	return c.applyAndWait(ctx, metadata, spec, timeout)
}

func (c cli) applyAndWait(
	ctx context.Context,
	metadata api.Metadata,
	spec api.Spec,
	timeout time.Duration,
) error {
	if c.remote != nil {
		var service api.Service
		requestCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		release := api.ReleaseRequest{Spec: spec, ResourceVersion: metadata.ResourceVersion}
		err := c.remote.json(
			requestCtx,
			http.MethodPut,
			c.remotePath(),
			release,
			&service,
		)
		if err != nil {
			return err
		}
		return c.wait(ctx, service, timeout)
	}

	data, err := json.Marshal(map[string]any{
		"apiVersion": api.Version,
		"kind":       api.Kind,
		"metadata":   metadata,
		"spec":       spec,
	})
	if err != nil {
		return err
	}

	command := exec.CommandContext( // #nosec G204 -- kubectl is fixed; the namespace is a separate option value.
		ctx,
		"kubectl",
		"-n",
		c.namespace,
		"apply",
		"--server-side",
		"--field-manager=kosm-cli",
		"-f",
		"-",
		"-o",
		"json",
	)
	command.Stdin = bytes.NewReader(data)
	command.Stderr = os.Stderr
	out, err := command.Output()
	if err != nil {
		return err
	}

	var service api.Service
	if err := json.Unmarshal(out, &service); err != nil {
		return err
	}

	return c.wait(ctx, service, timeout)
}

func (c cli) build(ctx context.Context) (string, error) {
	if err := checkDockerfile(); err != nil {
		return "", err
	}

	dir, err := os.MkdirTemp("", "kosm-build-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)

	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	repository := c.registry + "/" + c.manifest.Service.Name
	tag := repository + ":kosm-" + hex.EncodeToString(random[:])
	metadata := dir + "/metadata.json"

	fmt.Printf("Building and pushing %s\n", tag)
	err = stream(
		ctx,
		"docker",
		"buildx",
		"build",
		"--platform",
		c.platform,
		"--push",
		"-t",
		tag,
		"--metadata-file",
		metadata,
		".",
	)
	if err != nil {
		return "", err
	}

	data, err := os.ReadFile(metadata)
	if err != nil {
		return "", err
	}
	var result struct {
		Digest string `json:"containerimage.digest"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return "", err
	}

	return repository + "@" + result.Digest, nil
}

func (c cli) rollback(ctx context.Context, service api.Service, timeout time.Duration) error {
	target := service.Status.Current
	if target != nil && *target == service.Spec {
		target = service.Status.Previous
	}
	if target == nil {
		return errors.New("No successful release to roll back to")
	}

	metadata := api.Metadata{
		Finalizers: nil, UID: "", Generation: 0, DeletionTimestamp: nil,
		Name:            service.Metadata.Name,
		ResourceVersion: service.Metadata.ResourceVersion,
	}

	return c.applyAndWait(ctx, metadata, rollbackSpec(*target, service.Spec), timeout)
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
