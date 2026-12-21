package main

import (
	"strings"
	"testing"
	"time"

	"github.com/markmelix/kosm/internal/api"
)

type slowBinding struct {
	bindingStub

	started chan struct{}
	resume  chan struct{}
}

func (stub *slowBinding) Ensure(api.Service) (bool, error) {
	close(stub.started)
	<-stub.resume

	return false, errUnavailable
}

func TestBindingRetryAfterCompletion(t *testing.T) {
	t.Parallel()
	var stub slowBinding
	stub.started = make(chan struct{})
	stub.resume = make(chan struct{})
	var platform controller
	platform.postgres = &stub
	platform.client = &stub
	platform.imagePrefix = "registry"
	var service api.Service
	service.Metadata.Name = "demo"
	service.Metadata.UID = "uid"
	service.Metadata.ResourceVersion = "17"
	service.Metadata.Finalizers = []string{databaseFinalizer}
	service.Spec.Postgres = "test"
	service.Spec.Retention = api.Retain
	service.Spec.Image = "registry/demo@sha256:" + strings.Repeat("a", 64)
	service.Status.Phase = phaseProgressing
	retries := map[string]retry{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		platform.syncBindings("/services", []api.Service{service}, retries)
	}()

	select {
	case <-stub.started:
	case <-done:
		t.Fatal("missing provisioning attempt")
	}

	completed := time.Now()
	close(stub.resume)
	<-done
	next := retries[service.Metadata.UID]
	if next.delay == 0 || next.after.Before(completed.Add(next.delay)) {
		t.Fatal("retry started before completion")
	}

	service.Status.Phase = phaseFailed
	terminal := next.next(service)
	if terminal.delay != time.Minute || terminal.delay <= next.delay {
		t.Fatal("terminal error retried too quickly")
	}
}

func TestDispatchWhileBindingsBusy(t *testing.T) {
	t.Parallel()
	var platform controller
	var stub bindingStub
	platform.client = &stub
	var ordinary, bound api.Service
	ordinary.Metadata.Name = "demo"
	bound.Metadata.Name = "other"
	bound.Spec.Postgres = "test"
	busy := make(chan []api.Service)
	done := make(chan struct{})
	go func() {
		defer close(done)
		platform.dispatch("/services", []api.Service{bound, ordinary}, busy)
	}()

	select {
	case <-done:
		if stub.service.Status.Phase != phaseFailed {
			t.Fatal("ordinary service was not reconciled")
		}
	case <-time.After(time.Second):
		go func() { <-busy }()
		t.Fatal("ordinary service blocked")
	}
}
