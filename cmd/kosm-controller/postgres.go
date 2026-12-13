package main

import (
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/markmelix/kosm/internal/api"
)

const (
	phaseFailed       = "Failed"
	phaseProgressing  = "Progressing"
	metadataKey       = "metadata"
	databaseFinalizer = "platform.kosm.io/postgres"
)

var errMissingProvider = errors.New("restore PostgreSQL configuration before cleanup")

func (c controller) requiresRegistration(service api.Service) bool {
	return service.Spec.Postgres != "" && c.validService(service) &&
		c.postgres.Allows(service.Spec.Postgres) &&
		api.ValidPostgres(service.Spec.Postgres, service.Spec.Retention) &&
		!slices.Contains(service.Metadata.Finalizers, databaseFinalizer)
}

func (c controller) bind(service api.Service, status *api.Status) (string, string) {
	if !api.ValidPostgres(service.Spec.Postgres, service.Spec.Retention) ||
		!c.postgres.Allows(service.Spec.Postgres) {
		return phaseFailed, "PostgreSQL target is not allowed"
	}
	if !status.PostgresReady {
		ready, err := c.postgres.Ensure(service)
		if err != nil {
			return phaseFailed, err.Error()
		}
		if !ready {
			return phaseProgressing, "Waiting for the PostgreSQL database"
		}
		status.PostgresReady = true
	}

	return "", ""
}

func (c controller) finalize(path string, service api.Service) error {
	if !slices.Contains(service.Metadata.Finalizers, databaseFinalizer) {
		return nil
	}
	if !api.ValidPostgres(service.Spec.Postgres, service.Spec.Retention) ||
		!c.postgres.Allows(service.Spec.Postgres) {
		return errMissingProvider
	}
	done, err := c.postgres.Remove(service)
	if err != nil {
		return fmt.Errorf("retire binding: %w", err)
	}
	if !done {
		return nil
	}
	remaining := slices.DeleteFunc(
		slices.Clone(service.Metadata.Finalizers),
		func(item string) bool { return item == databaseFinalizer },
	)

	return c.setFinalizers(path, service, remaining)
}

func (c controller) setFinalizers(path string, service api.Service, finalizers []string) error {
	patch := object{
		metadataKey: object{
			"resourceVersion": service.Metadata.ResourceVersion,
			"finalizers":      finalizers,
		},
	}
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
