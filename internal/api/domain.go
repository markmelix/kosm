package api

import (
	"regexp"
	"strings"
)

const DomainResource = "kosmdomains"

var domainLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type DomainRequest struct {
	Domain string `json:"domain"`
}

type DomainInstructions struct {
	TXTName     string   `json:"txtName,omitempty"`
	TXTValue    string   `json:"txtValue,omitempty"`
	Nameservers []string `json:"nameservers,omitempty"`
	Ready       bool     `json:"ready"`
}

type DomainRecord struct {
	APIVersion string      `json:"apiVersion"`
	Kind       string      `json:"kind"`
	Metadata   Metadata    `json:"metadata"`
	Spec       DomainClaim `json:"spec"`
}

type DomainClaim struct {
	Domain  string `json:"domain"`
	Service string `json:"service"`
	Subject string `json:"subject"`
	Token   string `json:"token,omitempty"`
}

func ValidDomain(domain string) bool {
	const maxLength = 248

	labels := strings.Split(domain, ".")
	if len(domain) > maxLength || len(labels) < 2 {
		return false
	}

	for _, label := range labels {
		if !domainLabel.MatchString(label) {
			return false
		}
	}

	return labels[len(labels)-1][0] >= 'a' && labels[len(labels)-1][0] <= 'z'
}
