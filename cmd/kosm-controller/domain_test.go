package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/markmelix/kosm/internal/api"
)

type domainClientStub struct {
	deleted          []string
	certificateReady bool
}

func (stub *domainClientStub) Do(method, path, _ string, _, output any) error {
	if method == http.MethodDelete {
		stub.deleted = append(stub.deleted, path)

		return nil
	}

	response := `{"metadata":{"uid":"old-binding"},"spec":{"subject":"owner"}}`
	if strings.Contains(path, "/certificates/") {
		response = `{"status":{}}`
		if stub.certificateReady {
			response = `{"status":{"conditions":[{"type":"Ready","status":"True"}]}}`
		}
	}

	err := json.Unmarshal([]byte(response), output)
	if err != nil {
		return fmt.Errorf("decode domain fixture: %w", err)
	}

	return nil
}

func TestDomainSwitchRetiresOldRouteAfterCertificate(t *testing.T) {
	t.Parallel()

	const base = "/namespaces/kosm-test"
	var stub domainClientStub
	var platform controller
	platform.client = &stub

	var service api.Service
	service.Metadata.Name = "hello"
	service.Metadata.UID = "12345678"
	service.Spec.Domain = "new.example"
	service.Spec.DomainRetirement = api.DomainRetirement{
		Domain: "old.example", BindingUID: "old-binding", Route: "hello-12345678-domain",
	}
	var status api.Status

	phase, _ := platform.domainState(service, &status, base, "")
	if phase != phaseProgressing || len(stub.deleted) != 0 {
		t.Fatal("old resources must remain until the new certificate is ready")
	}

	stub.certificateReady = true
	phase, _ = platform.domainState(service, &status, base, "")
	domainPath := "/apis/" + api.Version + base + "/" + api.DomainResource
	expected := []string{
		"/apis/networking.k8s.io/v1" + base + "/ingresses/hello-12345678-domain",
		domainPath + "/" + api.DomainKey("pending", "old.example", "owner", "hello"),
		domainPath + "/" + api.DomainKey("bound", "old.example"),
	}
	if phase != phaseReady || status.RetiredDomainUID != "old-binding" ||
		!slices.Equal(stub.deleted, expected) {
		t.Fatalf("unexpected retirement: phase=%s status=%s deletions=%v",
			phase, status.RetiredDomainUID, stub.deleted)
	}

	platform.domainState(service, &status, base, "")
	if !slices.Equal(stub.deleted, expected) {
		t.Fatal("a completed retirement must not delete resources again")
	}
}

func TestDomainRemovalRetiresOldRouteWithoutCustomCertificate(t *testing.T) {
	t.Parallel()

	const base = "/namespaces/kosm-test"
	var stub domainClientStub
	var platform controller
	platform.client = &stub

	var service api.Service
	service.Metadata.Name = "hello"
	service.Metadata.UID = "12345678"
	service.Spec.DomainRetirement = api.DomainRetirement{
		Domain: "old.example", BindingUID: "old-binding", Route: "hello-12345678-domain",
	}
	var status api.Status

	phase, _ := platform.domainState(service, &status, base, "")
	if phase != phaseReady || status.RetiredDomainUID != "old-binding" {
		t.Fatalf(
			"expected completed retirement, got phase=%s status=%s",
			phase,
			status.RetiredDomainUID,
		)
	}
}
