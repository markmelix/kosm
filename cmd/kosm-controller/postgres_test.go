package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/markmelix/kosm/internal/api"
)

var errUnavailable = errors.New("temporary failure")

type bindingStub struct {
	service api.Service
	fail    bool
	ready   bool
	calls   int
	removed int
}

func (*bindingStub) Allows(string) bool                 { return true }
func (*bindingStub) Target(api.Service) (string, error) { return "original", nil }
func (*bindingStub) SecretName(api.Service) string      { return "secret" }
func (stub *bindingStub) Ensure(api.Service) (bool, error) {
	stub.calls++
	if stub.fail {
		return false, errUnavailable
	}

	return stub.ready, nil
}

func (stub *bindingStub) Remove(api.Service) (bool, error) {
	if stub.fail {
		return false, errUnavailable
	}
	stub.removed++

	return stub.ready, nil
}

func (stub *bindingStub) Do(method, path, _ string, input, _ any) error {
	if method != http.MethodPatch || !strings.HasPrefix(path, "/services/demo") {
		return errUnavailable
	}
	data, err := json.Marshal(input)
	if err != nil {
		return errUnavailable
	}
	before, err := json.Marshal(stub.service)
	if err != nil {
		return errUnavailable
	}
	after, err := jsonpatch.MergePatch(before, data)
	stub.service = api.Service{}
	if err != nil || json.Unmarshal(after, &stub.service) != nil {
		return errUnavailable
	}

	return nil
}

func TestBindingLifecycle(t *testing.T) {
	t.Parallel()
	var stub bindingStub
	service := &stub.service
	service.Metadata.Name = "demo"
	service.Metadata.Finalizers = []string{"other"}
	service.Spec.Image = "registry/demo@sha256:" + strings.Repeat("a", 64)
	service.Spec.Postgres = "test"
	service.Spec.Retention = api.Retain
	var platform controller
	platform.client = &stub
	platform.postgres = &stub
	platform.imagePrefix = "registry"
	step := func() {
		t.Helper()
		err := platform.reconcile("/services", stub.service)
		if err != nil {
			t.Fatal(err)
		}
	}
	step()
	if service.Status.PostgresTarget != "original" || stub.calls != 0 {
		t.Fatal("target not pinned first")
	}
	step()
	if !slices.Contains(service.Metadata.Finalizers, databaseFinalizer) || stub.calls != 0 {
		t.Fatal("missing cleanup guard")
	}
	stub.fail = true
	service.Status.PostgresReady = true
	step()
	if service.Status.PostgresReady || service.Status.Phase != phaseProgressing || stub.calls != 1 {
		t.Fatal("stale readiness or terminal failure")
	}
	stub.fail = false
	step()
	if service.Status.Phase != phaseProgressing || stub.calls != 2 {
		t.Fatal("expected provisioning retry")
	}
	stub.ready = true
	phase, _ := platform.bind(*service, &service.Status)
	if phase != "" || !service.Status.PostgresReady {
		t.Fatal("binding did not recover")
	}
	checkFinalizers(t, &stub, step)
}

func checkFinalizers(t *testing.T, stub *bindingStub, step func()) {
	t.Helper()
	service := &stub.service
	now := "now"
	service.Metadata.DeletionTimestamp = &now
	stub.fail = true
	var platform controller
	platform.client = stub
	platform.postgres = stub
	err := platform.finalize("/services", *service)
	if err == nil || !strings.Contains(service.Status.Message, "CleanupBlocked") ||
		!slices.Contains(service.Metadata.Finalizers, databaseFinalizer) {
		t.Fatal("cleanup failure missing")
	}
	stub.fail = false
	stub.ready = false
	step()
	if !slices.Contains(service.Metadata.Finalizers, databaseFinalizer) {
		t.Fatal("removed finalizer too early")
	}
	stub.ready = true
	step()
	if stub.removed != 2 || !slices.Equal(service.Metadata.Finalizers, []string{"other"}) {
		t.Fatal("unexpected finalizers")
	}
}

func TestReleaseHistoryMergePatch(t *testing.T) {
	t.Parallel()
	var stub bindingStub
	var platform controller
	platform.client = &stub
	var resumed api.Spec
	resumed.Image = "v2"
	resumed.Postgres = "test"
	resumed.Retention = api.Retain
	paused := resumed
	paused.Image = "v1"
	paused.PostgresPaused = true
	stub.service.Metadata.Name = "demo"
	stub.service.Status.Current = &paused
	stub.service.Status.Previous = &resumed
	stub.service.Spec = resumed
	status := stub.service.Status
	status.Current = &resumed
	status.Previous = &paused
	err := platform.writeStatus("/services", stub.service, status)
	if err != nil || *stub.service.Status.Current != stub.service.Spec ||
		*stub.service.Status.Previous != paused {
		t.Fatal("resume left stale release fields")
	}
	status.Previous = &resumed
	err = platform.writeStatus("/services", stub.service, status)
	if err != nil || *stub.service.Status.Previous != resumed {
		t.Fatal("previous release remained paused")
	}
}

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
