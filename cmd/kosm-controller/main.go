package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
)

type object = map[string]any

type controller struct {
	client              *kube.Client
	namespace           string
	domain              string
	ingressClass        string
	issuer              string
	wildcardCertificate string
	pullSecret          string
	imagePrefix         string
}

func main() {
	client, err := kube.InCluster()
	if err != nil {
		log.Fatal(err)
	}

	c := controller{
		client:              client,
		namespace:           os.Getenv("KOSM_NAMESPACE"),
		domain:              os.Getenv("KOSM_DOMAIN"),
		ingressClass:        os.Getenv("KOSM_INGRESS_CLASS"),
		issuer:              os.Getenv("KOSM_ISSUER"),
		wildcardCertificate: os.Getenv("KOSM_WILDCARD_CERTIFICATE"),
		pullSecret:          os.Getenv("KOSM_PULL_SECRET"),
		imagePrefix:         os.Getenv("KOSM_IMAGE_PREFIX"),
	}
	if c.namespace == "" || c.domain == "" || c.ingressClass == "" || c.imagePrefix == "" {
		log.Fatal("namespace, domain, ingress class and image prefix are required")
	}

	log.Printf("Reconciling services in %s", c.namespace)
	for {
		if err := c.sync(); err != nil {
			log.Print(err)
		}
		time.Sleep(3 * time.Second)
	}
}

func (c controller) sync() error {
	path := "/apis/" + api.Version + "/namespaces/" + c.namespace + "/" + api.Resource
	var list struct{ Items []api.Service }
	if err := c.client.Do(http.MethodGet, path, "", nil, &list); err != nil {
		return err
	}

	for _, service := range list.Items {
		if service.Metadata.DeletionTimestamp != nil {
			continue
		}
		if err := c.reconcile(path, service); err != nil {
			log.Printf("%s: %v", service.Metadata.Name, err)
		}
	}

	return nil
}

func (c controller) reconcile(path string, service api.Service) error {
	status := service.Status
	status.ObservedGeneration = service.Metadata.Generation

	scheme := "http"
	if c.certificateName("") != "" {
		scheme = "https"
	}
	host := service.Metadata.Name + "." + c.domain
	status.URL = scheme + "://" + host

	status.Phase, status.Message = c.rollout(service, host)
	if status.Phase == "Ready" && (status.Current == nil || *status.Current != service.Spec) {
		status.Previous = status.Current
		status.Current = &service.Spec
	}

	if status.Phase == service.Status.Phase && status.Message == service.Status.Message &&
		status.ObservedGeneration == service.Status.ObservedGeneration && status.URL == service.Status.URL {
		return nil
	}

	patch := object{
		"metadata": object{"resourceVersion": service.Metadata.ResourceVersion},
		"status":   status,
	}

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

func (c controller) rollout(service api.Service, host string) (string, string) {
	if !api.ValidName(service.Metadata.Name) ||
		!api.ValidImage(service.Spec.Image, c.imagePrefix, service.Metadata.Name) {
		return "Failed", "Service name or image does not match the platform policy"
	}

	name := service.Metadata.Name + "-" + service.Metadata.UID[:8]
	base := "/namespaces/" + c.namespace
	var deployment deploymentState

	err := c.apply(
		"/apis/apps/v1"+base+"/deployments",
		name,
		service,
		c.deployment(service),
		&deployment,
	)
	if err != nil {
		return "Failed", err.Error()
	}
	err = c.apply(
		"/api/v1"+base+"/services",
		name,
		service,
		serviceObject(service),
		nil,
	)
	if err != nil {
		return "Failed", err.Error()
	}
	err = c.apply(
		"/apis/networking.k8s.io/v1"+base+"/ingresses",
		name,
		service,
		c.ingress(name, host),
		nil,
	)
	if err != nil {
		return "Failed", err.Error()
	}

	if deployment.Status.ObservedGeneration >= deployment.Metadata.Generation {
		if deployment.Status.UpdatedReplicas == 1 && deployment.Status.Replicas == 1 &&
			deployment.Status.AvailableReplicas == 1 {
			return c.endpointState(name, base)
		}

		for _, condition := range deployment.Status.Conditions {
			if condition.Reason == "ProgressDeadlineExceeded" ||
				condition.Type == "ReplicaFailure" && condition.Status == "True" {
				return "Failed", condition.Message
			}
		}
	}

	return "Progressing", "Waiting for the new container to pass HTTP readiness on /"
}

func (c controller) endpointState(name, base string) (string, string) {
	certificateName := c.certificateName(name)
	if certificateName == "" {
		return "Ready", "Application rollout completed"
	}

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
		return "Progressing", "Waiting for cert-manager to create the Certificate"
	}
	if err != nil {
		return "Failed", err.Error()
	}
	for _, condition := range certificate.Status.Conditions {
		if condition.Type == "Ready" {
			if condition.Status == "True" {
				return "Ready", "Application rollout and certificate are ready"
			}
			return "Progressing", condition.Message
		}
	}

	return "Progressing", fmt.Sprintf("Waiting for certificate %s", certificateName)
}
