// Package main reconciles Kosm services and their Kubernetes resources.
package main

import (
	"log"
	"os"

	"github.com/markmelix/kosm/internal/kube"
	"github.com/markmelix/kosm/internal/postgres"
)

type object = map[string]any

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
	log.Print("Starting service reconciliation")
	c.poll()
}
