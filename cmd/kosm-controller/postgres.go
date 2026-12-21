package main

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/postgres"
)

const (
	phaseFailed       = "Failed"
	phaseProgressing  = "Progressing"
	databaseFinalizer = "platform.kosm.io/postgres"
)

var errMissingProvider = errors.New("restore PostgreSQL configuration before cleanup")

type bindings interface {
	Allows(cluster string) bool
	Target(service api.Service) (string, error)
	Ensure(service api.Service) (bool, error)
	Remove(service api.Service) (bool, error)
	SecretName(service api.Service) string
}

func (c controller) requiresRegistration(service api.Service) bool {
	return !service.Spec.PostgresPaused && service.Spec.Postgres != "" && c.validService(service) &&
		c.postgres.Allows(service.Spec.Postgres) &&
		api.ValidPostgres(service.Spec.Postgres, service.Spec.Retention) &&
		!slices.Contains(service.Metadata.Finalizers, databaseFinalizer)
}

func (c controller) register(path string, service api.Service) error {
	if service.Status.PostgresTarget == "" {
		return c.pinTarget(path, service)
	}

	finalizers := append(slices.Clone(service.Metadata.Finalizers), databaseFinalizer)

	return c.setFinalizers(path, service, finalizers)
}

func (c controller) pinTarget(path string, service api.Service) error {
	status := service.Status
	status.Phase = phaseProgressing
	status.Message = "Verifying PostgreSQL target"

	targetID, err := c.postgres.Target(service)
	if err != nil {
		status.Message = err.Error()
		if postgres.Terminal(err) {
			status.Phase = phaseFailed
		}

		status.ObservedGeneration = service.Metadata.Generation
	}

	status.PostgresTarget = targetID

	return c.writeStatus(path, service, status)
}

func (c controller) bind(service api.Service, status *api.Status) (string, string) {
	if !api.ValidPostgres(service.Spec.Postgres, service.Spec.Retention) ||
		!c.postgres.Allows(service.Spec.Postgres) {
		return phaseFailed, "PostgreSQL target is not allowed"
	}

	status.PostgresReady = false
	ready, err := c.postgres.Ensure(service)
	if postgres.Terminal(err) {
		return phaseFailed, err.Error()
	}

	if err != nil {
		return phaseProgressing, err.Error()
	}

	if !ready {
		return phaseProgressing, "Waiting for the PostgreSQL database"
	}

	status.PostgresReady = true
	status.PostgresBound = true

	return "", ""
}

func (c controller) finalize(path string, service api.Service) error {
	if !slices.Contains(service.Metadata.Finalizers, databaseFinalizer) {
		return nil
	}

	if !api.ValidPostgres(service.Spec.Postgres, service.Spec.Retention) ||
		!c.postgres.Allows(service.Spec.Postgres) {
		return c.blocked(path, service, errMissingProvider)
	}

	done, err := c.postgres.Remove(service)
	if err != nil {
		return c.blocked(path, service, err)
	}

	if !done {
		status := service.Status
		status.Phase = phaseProgressing
		status.PostgresReady = false
		status.Message = "Waiting for PostgreSQL cleanup"

		return c.writeStatus(path, service, status)
	}

	remaining := slices.DeleteFunc(
		slices.Clone(service.Metadata.Finalizers),
		func(item string) bool { return item == databaseFinalizer },
	)

	return c.setFinalizers(path, service, remaining)
}

func (c controller) blocked(path string, service api.Service, reason error) error {
	status := service.Status
	status.Phase = phaseProgressing
	status.PostgresReady = false
	status.Message = "CleanupBlocked: " + reason.Error()

	return errors.Join(reason, c.writeStatus(path, service, status))
}

func (c controller) setFinalizers(path string, service api.Service, finalizers []string) error {
	patch := api.NewFinalizersPatch(service.Metadata.ResourceVersion, finalizers)

	err := c.client.Do(
		http.MethodPatch,
		path+"/"+service.Metadata.Name,
		"application/merge-patch+json",
		patch,
		nil,
	)
	if err != nil {
		return fmt.Errorf("update PostgreSQL finalizer: %w", err)
	}

	return nil
}
