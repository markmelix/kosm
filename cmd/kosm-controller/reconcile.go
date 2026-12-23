package main

import (
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"time"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
)

const (
	phaseReady = "Ready"
	httpScheme = "http"
)

func (c controller) reconcile(path string, service api.Service) error {
	if service.Metadata.DeletionTimestamp != nil {
		return c.finalize(path, service)
	}

	if c.requiresRegistration(service) {
		return c.register(path, service)
	}

	host := service.Metadata.Name + "." + c.domain
	status := c.rolloutStatus(service, host)

	return c.writeStatus(path, service, status)
}

func (c controller) rolloutStatus(service api.Service, host string) api.Status {
	status := service.Status
	status.ObservedGeneration = service.Metadata.Generation
	status.PostgresReady = false
	status.URL = c.serviceURL(host)
	if service.Spec.Domain != "" {
		status.URL = "https://" + service.Spec.Domain
	}

	status.Phase, status.Message = c.rollout(service, host, &status)
	if status.Phase == phaseReady && (status.Current == nil || *status.Current != service.Spec) {
		status.Previous = status.Current
		status.Current = &service.Spec
	}

	recordRelease(service, &status)

	return status
}

func recordRelease(service api.Service, status *api.Status) {
	const historyLimit = 30

	if service.Spec.Source.Commit == "" ||
		(status.Phase != phaseReady && status.Phase != "Failed") {
		return
	}

	record := api.ReleaseRecord{
		ID: service.Metadata.Generation, Phase: status.Phase, Spec: service.Spec,
		At: time.Now().UTC().Format(time.RFC3339),
	}
	history := slices.Clone(status.History)
	if len(history) > 0 && history[0].ID == record.ID {
		if history[0].Phase == record.Phase || history[0].Phase == phaseReady {
			return
		}

		history[0] = record
	} else {
		history = append([]api.ReleaseRecord{record}, history...)
	}

	status.History = history[:min(len(history), historyLimit)]
}

func (c controller) serviceURL(host string) string {
	scheme := httpScheme
	if c.certificateName("") != "" {
		scheme = "https"
	}

	return scheme + "://" + host
}

func (c controller) writeStatus(path string, service api.Service, status api.Status) error {
	if reflect.DeepEqual(status, service.Status) {
		return nil
	}

	patch := api.NewStatusPatch(service.Metadata.ResourceVersion, status)

	err := c.client.Do(
		http.MethodPatch,
		path+"/"+service.Metadata.Name+"/status",
		"application/merge-patch+json",
		patch, nil,
	)
	if err != nil {
		return fmt.Errorf("update service status: %w", err)
	}

	return nil
}

func (c controller) validService(service api.Service) bool {
	return api.ValidName(service.Metadata.Name) &&
		api.ValidImage(service.Spec.Image, c.imagePrefix, service.Metadata.Name)
}

func (c controller) rollout(
	service api.Service,
	host string,
	status *api.Status,
) (string, string) {
	if service.Spec.PostgresPaused && service.Spec.Postgres == "" {
		return phaseFailed, "Cannot pause an absent database"
	}

	if !c.validService(service) {
		return phaseFailed, "Service name or image does not match the platform policy"
	}

	if service.Spec.Postgres != "" && !service.Spec.PostgresPaused {
		phase, message := c.bind(service, status)
		if phase != "" {
			return phase, message
		}
	}

	return c.applyWorkload(service, host, status)
}

func (c controller) applyWorkload(
	service api.Service,
	host string,
	status *api.Status,
) (string, string) {
	name := service.Metadata.Name + "-" + service.Metadata.UID[:8]
	base := "/namespaces/" + c.namespace
	deployment, err := c.applyWorkloadResources(service, host, name, base)
	if err != nil {
		return phaseFailed, err.Error()
	}

	phase, message := deploymentRollout(deployment)
	if phase != phaseReady {
		return phase, message
	}

	phase, message = c.endpointState(name, base)
	if phase == phaseReady && service.Spec.Domain != "" {
		return c.customDomainState(service, status, base)
	}

	return phase, message
}

func (c controller) applyWorkloadResources(
	service api.Service,
	host, name, base string,
) (deploymentState, error) {
	var deployment deploymentState

	err := c.apply(
		"/apis/apps/v1"+base+"/deployments",
		name,
		service,
		c.deployment(service),
		&deployment,
	)
	if err != nil {
		return deployment, err
	}

	err = c.apply(
		"/api/v1"+base+"/services",
		name,
		service,
		serviceObject(service),
		nil,
	)
	if err != nil {
		return deployment, err
	}

	err = c.apply(
		"/apis/networking.k8s.io/v1"+base+"/ingresses",
		name,
		service,
		c.ingress(name, host),
		nil,
	)
	if err != nil {
		return deployment, err
	}

	if service.Spec.Domain != "" {
		err = c.apply(
			"/apis/networking.k8s.io/v1"+base+"/ingresses",
			service.DomainRoute(),
			service,
			c.customIngress(name, service.DomainRoute(), service.Spec.Domain),
			nil,
		)
		if err != nil {
			return deployment, err
		}
	}

	return deployment, nil
}

func deploymentRollout(deployment deploymentState) (string, string) {
	if deployment.Status.ObservedGeneration >= deployment.Metadata.Generation {
		if deployment.Status.UpdatedReplicas == 1 && deployment.Status.Replicas == 1 &&
			deployment.Status.AvailableReplicas == 1 {
			return phaseReady, ""
		}

		for _, condition := range deployment.Status.Conditions {
			if condition.Reason == "ProgressDeadlineExceeded" ||
				condition.Type == "ReplicaFailure" && condition.Status == "True" {
				return phaseFailed, condition.Message
			}
		}
	}

	return phaseProgressing, "Waiting for the new container to pass HTTP readiness on /"
}

func (c controller) endpointState(name, base string) (string, string) {
	certificateName := c.certificateName(name)
	if certificateName == "" {
		return phaseReady, "Application rollout completed"
	}

	return c.certificateState(certificateName, base)
}

func (c controller) certificateState(certificateName, base string) (string, string) {
	var certificate struct {
		Status struct {
			Conditions []condition
		}
	}
	err := c.client.Do(
		http.MethodGet,
		"/apis/cert-manager.io/v1"+base+"/certificates/"+certificateName,
		"",
		nil,
		&certificate,
	)
	var apiError *kube.Error
	if errors.As(err, &apiError) && apiError.Code == http.StatusNotFound {
		return phaseProgressing, "Waiting for cert-manager to create the Certificate"
	}

	if err != nil {
		return phaseFailed, err.Error()
	}

	for _, condition := range certificate.Status.Conditions {
		if condition.Type == phaseReady {
			if condition.Status == "True" {
				return phaseReady, "Application rollout and certificate are ready"
			}

			return phaseProgressing, condition.Message
		}
	}

	return phaseProgressing, "Waiting for certificate " + certificateName
}
