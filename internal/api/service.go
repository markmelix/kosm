// Package api defines the HTTP and Kubernetes contracts shared by Kosm components.
package api

import (
	"regexp"
	"strings"
)

const (
	ServicesPath = "/v1/services"
	Version      = "platform.kosm.io/v1alpha1"
	Resource     = "kosmservices"
	Kind         = "KosmService"
	OwnerLabel   = "platform.kosm.io/service-uid"
)

type Metadata struct {
	Name              string   `json:"name"`
	UID               string   `json:"uid,omitempty"`
	Generation        int64    `json:"generation,omitempty"`
	ResourceVersion   string   `json:"resourceVersion,omitempty"`
	Finalizers        []string `json:"finalizers,omitempty"`
	DeletionTimestamp *string  `json:"deletionTimestamp,omitempty"`
}

type Service struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       Spec     `json:"spec"`
	Status     Status   `json:"status,omitzero"`
}

type ServiceSummary struct {
	Name  string `json:"name"`
	Phase string `json:"phase"`
	URL   string `json:"url"`
}

func (s Service) Phase() string {
	if s.Metadata.Generation != s.Status.ObservedGeneration || s.Status.Phase == "" {
		return "Pending"
	}

	return s.Status.Phase
}

type Spec struct {
	PrivateSource    bool             `json:"privateSource,omitempty"`
	Source           GitSource        `json:"source,omitzero"`
	Actor            string           `json:"actor,omitempty"`
	DomainRetirement DomainRetirement `json:"domainRetirement,omitzero"`
	Domain           string           `json:"domain,omitempty"`
	PostgresPaused   bool             `json:"postgresPaused"`
	Postgres         string           `json:"postgres,omitempty"`
	Retention        string           `json:"retention,omitempty"`
	Image            string           `json:"image"`
	Port             int              `json:"port"`
}

type Status struct {
	History            []ReleaseRecord `json:"history,omitempty"`
	RetiredDomainUID   string          `json:"retiredDomainUid,omitempty"`
	PostgresBound      bool            `json:"postgresBound,omitempty"`
	PostgresReady      bool            `json:"postgresReady"`
	PostgresTarget     string          `json:"postgresTarget,omitempty"`
	ObservedGeneration int64           `json:"observedGeneration"`
	Phase              string          `json:"phase"`
	Message            string          `json:"message"`
	URL                string          `json:"url"`
	Current            *Spec           `json:"current"`
	Previous           *Spec           `json:"previous"`
}

func ValidName(name string) bool {
	return name != "kosm" &&
		name != "api" &&
		name != "mcp" &&
		name != "controller" &&
		name != "canary" &&
		namePattern.MatchString(name)
}

func ValidImage(image, prefix, name string) bool {
	digest, ok := strings.CutPrefix(image, strings.TrimSuffix(prefix, "/")+"/"+name+"@")

	return ok && digestPattern.MatchString(digest)
}

var (
	namePattern   = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$`)
	digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
)

const Retain = "retain"

var clusterName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

func ValidPostgres(cluster, retention string) bool {
	if cluster == "" {
		return retention == ""
	}

	return clusterName.MatchString(cluster) && (retention == Retain || retention == "delete")
}
