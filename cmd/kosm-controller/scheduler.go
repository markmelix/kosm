package main

import (
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/markmelix/kosm/internal/api"
)

const pollInterval = 3 * time.Second

func (c controller) poll() {
	path := "/apis/" + api.Version + "/namespaces/" + c.namespace + "/" + api.Resource
	batches := make(chan []api.Service)
	go c.processBindings(path, batches)

	for {
		var list struct{ Items []api.Service }
		err := c.client.Do(http.MethodGet, path, "", nil, &list)
		if err != nil {
			log.Print(err)
		} else {
			c.dispatch(path, list.Items, batches)
		}

		time.Sleep(pollInterval)
	}
}

func (c controller) dispatch(path string, services []api.Service, batches chan<- []api.Service) {
	select {
	case batches <- services:
	default:
	}

	for _, service := range services {
		if service.Spec.Postgres == "" {
			c.run(path, service)
		}
	}
}

func (c controller) processBindings(path string, batches <-chan []api.Service) {
	retries := map[string]retry{}

	for services := range batches {
		c.syncBindings(path, services, retries)
	}
}

func (c controller) syncBindings(path string, services []api.Service, retries map[string]retry) {
	const workers = 4
	slots := make(chan struct{}, workers)
	var jobs sync.WaitGroup
	next := make([]retry, len(services))

	for index, service := range services {
		if service.Spec.Postgres == "" {
			continue
		}

		previous := retries[service.Metadata.UID]
		if previous.version == service.Metadata.ResourceVersion &&
			time.Now().Before(previous.after) {
			next[index] = previous

			continue
		}

		slots <- struct{}{}
		jobs.Go(func() {
			defer func() { <-slots }()
			c.run(path, service)
			if shouldRetryBinding(service.Status) {
				next[index] = previous.next(service)
			}
		})
	}

	jobs.Wait()
	clear(retries)

	for _, state := range next {
		if state.delay > 0 {
			retries[state.uid] = state
		}
	}
}

func shouldRetryBinding(status api.Status) bool {
	return status.Phase == phaseFailed ||
		status.Phase == phaseProgressing && !status.PostgresReady
}

func (c controller) run(path string, service api.Service) {
	err := c.reconcile(path, service)
	if err != nil {
		log.Printf("%s: %v", service.Metadata.Name, err)
	}
}

type retry struct {
	uid     string
	version string
	after   time.Time
	delay   time.Duration
}

func (r retry) next(service api.Service) retry {
	const ceiling = 12 * time.Second
	delay := pollInterval
	if service.Status.Phase == phaseFailed {
		delay = time.Minute
	} else if r.version == service.Metadata.ResourceVersion {
		delay = min(ceiling, r.delay+r.delay)
	}

	return retry{
		uid:     service.Metadata.UID,
		version: service.Metadata.ResourceVersion,
		after:   time.Now().Add(delay),
		delay:   delay,
	}
}
