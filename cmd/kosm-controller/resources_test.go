package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/postgres"
)

func TestIngressWildcardCertificate(t *testing.T) {
	c := controller{issuer: "letsencrypt-http01", wildcardCertificate: "kosm-wildcard-tls"}
	ingress := c.ingress("hello-12345678", "hello.kosm.socrat.alchemmist.xyz")

	if _, ok := ingress["metadata"].(object)["annotations"]; ok {
		t.Fatal("Shared TLS must skip per-service certificate issuance")
	}

	tls := ingress["spec"].(object)["tls"].([]object)
	if tls[0]["secretName"] != "kosm-wildcard-tls" {
		t.Fatal("Ingress must select the shared TLS Secret")
	}

	c.wildcardCertificate = ""
	ingress = c.ingress("hello-12345678", "hello.kosm.socrat.alchemmist.xyz")
	annotations := ingress["metadata"].(object)["annotations"].(object)
	if annotations["cert-manager.io/cluster-issuer"] != "letsencrypt-http01" ||
		c.certificateName("hello") != "hello-tls" {
		t.Fatal("Per-service TLS must remain available")
	}
}

func TestPostgresPodBinding(t *testing.T) {
	t.Parallel()
	var service api.Service
	service.Metadata.UID = "service-uid"
	var platform controller
	var err error
	platform.postgres, err = postgres.Load("", "test", nil)
	if err != nil {
		t.Fatal(err)
	}

	before, err := json.Marshal(platform.deployment(service))
	if err != nil || bytes.Contains(before, []byte(postgres.DSNKey)) {
		t.Fatal("ordinary workload received a binding")
	}

	service.Spec.Postgres = "preview-db"
	service.Spec.Retention = api.Retain
	phase, _ := platform.bind(service, &service.Status)
	if phase != phaseFailed {
		t.Fatal("controller must reject an unconfigured cluster")
	}

	after, err := json.Marshal(platform.deployment(service))
	if err != nil {
		t.Fatal(err)
	}

	for _, field := range []string{postgres.DSNKey, "secretKeyRef", platform.postgres.SecretName(service), "ca.crt"} {
		if !bytes.Contains(after, []byte(field)) {
			t.Fatalf("missing binding field %s", field)
		}
	}

	if bytes.Contains(after, []byte("postgresql://")) {
		t.Fatal("DSN should not be in the Deployment")
	}
}

func TestCustomIngressUsesItsOwnCertificate(t *testing.T) {
	t.Parallel()

	var platform controller
	platform.ingressClass = "traefik"
	platform.issuer = "letsencrypt-http01"
	platform.wildcardCertificate = "kosm-wildcard-tls"

	ingress := platform.customIngress("hello-resource", "hello-resource-domain", "example.org")
	metadata, present := ingress["metadata"].(object)
	if !present {
		t.Fatal("ingress is missing metadata")
	}

	annotations, present := metadata["annotations"].(object)
	if !present || annotations["cert-manager.io/cluster-issuer"] != platform.issuer {
		t.Fatal("custom domain must use the configured issuer")
	}

	spec, present := ingress["spec"].(object)
	if !present {
		t.Fatal("ingress is missing a spec")
	}

	tls, present := spec["tls"].([]object)
	if !present || len(tls) != 1 || tls[0]["secretName"] != "hello-resource-domain-tls" {
		t.Fatal("custom domain must use its own TLS secret")
	}

	hosts, present := tls[0]["hosts"].([]string)
	if !present || len(hosts) != 1 || hosts[0] != "example.org" {
		t.Fatal("certificate must cover the custom domain")
	}
}
