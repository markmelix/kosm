package main

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"reflect"
	"sync"
	"time"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
	"github.com/markmelix/kosm/internal/postgres"
)

type object = map[string]any

type bindings interface {
	Allows(cluster string) bool
	Target(service api.Service) (string, error)
	Ensure(service api.Service) (bool, error)
	Remove(service api.Service) (bool, error)
	SecretName(service api.Service) string
}

type controller struct {
	postgres            bindings
	client              postgres.Client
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

	provider, err := postgres.Load(os.Getenv("KOSM_POSTGRES_CONFIG"), c.namespace, client)
	if err != nil {
		log.Fatal(err)
	}
	defer provider.Close()
	c.postgres = provider
	log.Printf("Reconciling services in %s", c.namespace)
	go c.poll(databaseServices)
	c.poll(ordinaryServices)
}

type serviceGroup bool

const (
	ordinaryServices serviceGroup = false
	databaseServices serviceGroup = true
)

func (c controller) poll(group serviceGroup) {
	retries := map[string]retry{}
	for {
		err := c.sync(group, retries)
		if err != nil {
			log.Print(err)
		}
		time.Sleep(3 * time.Second)
	}
}

type retry struct {
	version string
	after   time.Time
	delay   time.Duration
}

func (r retry) next(service api.Service) retry {
	const ceiling = 12 * time.Second
	const initial = 3 * time.Second
	delay := initial
	if service.Status.Phase == phaseFailed {
		delay = time.Minute
	} else if r.version == service.Metadata.ResourceVersion {
		delay = min(ceiling, r.delay+r.delay)
	}

	return retry{
		version: service.Metadata.ResourceVersion,
		after:   time.Now().Add(delay),
		delay:   delay,
	}
}

func (c controller) sync(group serviceGroup, retries map[string]retry) error {
	path := "/apis/" + api.Version + "/namespaces/" + c.namespace + "/" + api.Resource
	var list struct{ Items []api.Service }
	err := c.client.Do(http.MethodGet, path, "", nil, &list)
	if err != nil {
		return err
	}
	if group == ordinaryServices {
		for _, service := range list.Items {
			if service.Spec.Postgres == "" {
				c.run(path, service)
			}
		}

		return nil
	}
	c.syncBindings(path, list.Items, retries)

	return nil
}

func (c controller) syncBindings(path string, services []api.Service, retries map[string]retry) {
	const workers = 4
	var jobs sync.WaitGroup
	slots := make(chan struct{}, workers)
	completed := make(chan retryResult, len(services))
	for _, service := range services {
		if service.Spec.Postgres == "" {
			continue
		}
		uid := service.Metadata.UID
		previous := retries[uid]
		if previous.version == service.Metadata.ResourceVersion &&
			time.Now().Before(previous.after) {
			completed <- retryResult{uid: uid, retry: previous}

			continue
		}
		slots <- struct{}{}
		jobs.Add(1)
		go func() {
			defer jobs.Done()
			defer func() { <-slots }()
			c.run(path, service)
			if service.Status.Phase == phaseFailed ||
				service.Status.Phase == phaseProgressing && !service.Status.PostgresReady {
				completed <- retryResult{uid: uid, retry: previous.next(service)}
			}
		}()
	}
	jobs.Wait()
	clear(retries)
	close(completed)
	for result := range completed {
		retries[result.uid] = result.retry
	}
}

type retryResult struct {
	uid   string
	retry retry
}

func (c controller) run(path string, service api.Service) {
	err := c.reconcile(path, service)
	if err != nil {
		log.Printf("%s: %v", service.Metadata.Name, err)
	}
}

func (c controller) reconcile(path string, service api.Service) error {
	if service.Metadata.DeletionTimestamp != nil {
		return c.finalize(path, service)
	}
	if c.requiresRegistration(service) {
		return c.register(path, service)
	}
	status := service.Status
	status.ObservedGeneration = service.Metadata.Generation
	status.PostgresReady = false

	scheme := "http"
	if c.certificateName("") != "" {
		scheme = "https"
	}
	host := service.Metadata.Name + "." + c.domain
	status.URL = scheme + "://" + host

	status.Phase, status.Message = c.rollout(service, host, &status)
	if status.Phase == "Ready" && (status.Current == nil || *status.Current != service.Spec) {
		status.Previous = status.Current
		status.Current = &service.Spec
	}

	return c.writeStatus(path, service, status)
}

func (c controller) writeStatus(path string, service api.Service, status api.Status) error {
	if reflect.DeepEqual(status, service.Status) {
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
		return "Failed", "Service name or image does not match the platform policy"
	}

	if service.Spec.Postgres != "" && !service.Spec.PostgresPaused {
		phase, message := c.bind(service, status)
		if phase != "" {
			return phase, message
		}
	}

	return c.applyWorkload(service, host)
}

func (c controller) applyWorkload(service api.Service, host string) (string, string) {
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
