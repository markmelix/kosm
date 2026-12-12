package main

import "testing"

func TestIngressWildcardCertificate(t *testing.T) {
	c := controller{issuer: "letsencrypt-http01", wildcardCertificate: "kosm-wildcard-tls"}
	ingress := c.ingress("hello-12345678", "hello.apps.socrat.alchemmist.xyz")

	if _, ok := ingress["metadata"].(object)["annotations"]; ok {
		t.Fatal("Shared TLS must skip per-service certificate issuance")
	}
	tls := ingress["spec"].(object)["tls"].([]object)
	if tls[0]["secretName"] != "kosm-wildcard-tls" {
		t.Fatal("Ingress must select the shared TLS Secret")
	}

	c.wildcardCertificate = ""
	ingress = c.ingress("hello-12345678", "hello.apps.socrat.alchemmist.xyz")
	annotations := ingress["metadata"].(object)["annotations"].(object)
	if annotations["cert-manager.io/cluster-issuer"] != "letsencrypt-http01" ||
		c.certificateName("hello") != "hello-tls" {
		t.Fatal("Per-service TLS must remain available")
	}
}
