package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
	"golang.org/x/net/publicsuffix"
)

type domainSubject struct{}

var (
	errDomainSwitchPending = errors.New("wait for the previous domain switch to finish")
	errDomainConflict      = errors.New("domain is bound to another account or service")
	errDomainUnverified    = errors.New("verify and delegate the domain before deploying")
)

func (s server) prepareDomain(response http.ResponseWriter, request *http.Request) {
	const maxDomainRequest = 1024

	var input api.DomainRequest
	err := json.NewDecoder(http.MaxBytesReader(response, request.Body, maxDomainRequest)).
		Decode(&input)
	if err != nil || !validCustomDomain(input.Domain) {
		http.Error(response, "Use a registered domain such as example.com", http.StatusBadRequest)

		return
	}

	if len(s.domainNS) == 0 {
		http.Error(response, "Custom domains are disabled", http.StatusServiceUnavailable)

		return
	}

	claim := api.DomainClaim{
		Domain: input.Domain, Service: request.PathValue("name"),
		Subject: requestSubject(request), Token: "",
	}
	current, err := s.lookup(request.Context(), claim.Service)
	if err != nil && !missingDomain(err) {
		kubeError(response, err)

		return
	}

	if err == nil && current.Spec.Domain != "" {
		err = s.checkDomain(request.Context(), request, current.Spec.Domain)
		if err != nil {
			domainError(response, err)

			return
		}
	}

	instructions, err := s.domainInstructions(request.Context(), claim)
	if err != nil {
		domainError(response, err)

		return
	}

	writeJSON(response, instructions)
}

func validCustomDomain(domain string) bool {
	suffix, icann := publicsuffix.PublicSuffix(domain)
	root, err := publicsuffix.EffectiveTLDPlusOne(domain)

	return api.ValidDomain(domain) && icann && suffix != domain && err == nil &&
		root == domain && domain != "alchemmist.xyz"
}

func (s server) domainInstructions(
	ctx context.Context,
	claim api.DomainClaim,
) (api.DomainInstructions, error) {
	var instructions api.DomainInstructions
	key := api.DomainKey("bound", claim.Domain)
	binding, err := s.readDomain(ctx, key)
	if err == nil {
		if !sameDomainOwner(binding, claim) {
			return instructions, errDomainConflict
		}

		return s.delegationInstructions(ctx, claim.Domain), nil
	}

	if !missingDomain(err) {
		return instructions, err
	}

	instructions = s.delegationInstructions(ctx, claim.Domain)
	if instructions.Ready {
		return api.DomainInstructions{}, errDomainUnverified
	}

	challenge, err := s.domainChallenge(ctx, claim)
	if err != nil {
		return instructions, err
	}

	txtName := "_kosm." + claim.Domain
	if !domainTXTMatches(ctx, txtName, challenge.Token) {
		return api.DomainInstructions{
			TXTName: txtName, TXTValue: challenge.Token,
			Nameservers: nil, Ready: false,
		}, nil
	}

	err = s.createDomain(ctx, key, claim)
	if !conflictingDomain(err) {
		return instructions, err
	}

	binding, err = s.readDomain(ctx, key)
	if err == nil && !sameDomainOwner(binding, claim) {
		return instructions, errDomainConflict
	}

	return instructions, err
}

func domainTXTMatches(ctx context.Context, name, token string) bool {
	values, err := net.DefaultResolver.LookupTXT(ctx, name+".")

	return err == nil && slices.Contains(values, token)
}

func (s server) delegationInstructions(ctx context.Context, domain string) api.DomainInstructions {
	names, err := net.DefaultResolver.LookupNS(ctx, domain+".")
	ready := err == nil && len(names) == len(s.domainNS)
	for _, name := range names {
		ready = ready &&
			slices.Contains(s.domainNS, strings.ToLower(strings.TrimSuffix(name.Host, ".")))
	}

	return api.DomainInstructions{Ready: ready, Nameservers: s.domainNS, TXTName: "", TXTValue: ""}
}

func (s server) domainChallenge(
	ctx context.Context,
	claim api.DomainClaim,
) (api.DomainClaim, error) {
	key := api.DomainKey("pending", claim.Domain, claim.Subject, claim.Service)
	challenge, err := s.readDomain(ctx, key)
	if !missingDomain(err) {
		return challenge, err
	}

	claim.Token = rand.Text()
	err = s.createDomain(ctx, key, claim)
	if conflictingDomain(err) {
		return s.readDomain(ctx, key)
	}

	return claim, err
}

func (s server) domainPath() string {
	return "/apis/" + api.Version + "/namespaces/" + s.namespace + "/" + api.DomainResource
}

func (s server) readDomain(ctx context.Context, key string) (api.DomainClaim, error) {
	record, err := s.readDomainRecord(ctx, key)

	return record.Spec, err
}

func (s server) readDomainRecord(ctx context.Context, key string) (api.DomainRecord, error) {
	var record api.DomainRecord
	err := s.client.DoContext(ctx, http.MethodGet, s.domainPath()+"/"+key, "", nil, &record)
	if err != nil {
		return record, fmt.Errorf("read domain: %w", err)
	}

	return record, nil
}

func (s server) createDomain(ctx context.Context, key string, claim api.DomainClaim) error {
	var record api.DomainRecord
	record.APIVersion = api.Version
	record.Kind = "KosmDomain"
	record.Metadata.Name = key
	record.Spec = claim

	err := s.client.DoContext(ctx, http.MethodPost, s.domainPath(), "application/json", record, nil)
	if err != nil {
		return fmt.Errorf("create domain: %w", err)
	}

	return nil
}

func (s server) publicDomains(response http.ResponseWriter, request *http.Request) {
	if len(s.domainNS) == 0 {
		http.NotFound(response, request)

		return
	}

	var records struct {
		Items []api.DomainRecord `json:"items"`
	}

	err := s.client.DoContext(request.Context(), http.MethodGet, s.domainPath(), "", nil, &records)
	if err != nil {
		kubeError(response, err)

		return
	}

	domains := make([]string, 0)
	for _, record := range records.Items {
		if strings.HasPrefix(record.Metadata.Name, "bound-") {
			domains = append(domains, record.Spec.Domain)
		}
	}

	slices.Sort(domains)
	writeJSON(response, domains)
}

func requestSubject(request *http.Request) string {
	subject, _ := request.Context().Value(domainSubject{}).(string)

	return subject
}

func sameDomainOwner(a, b api.DomainClaim) bool {
	return a.Domain == b.Domain && a.Service == b.Service && a.Subject == b.Subject
}

func missingDomain(err error) bool {
	var response *kube.Error

	return errors.As(err, &response) && response.Code == http.StatusNotFound
}

func conflictingDomain(err error) bool {
	var response *kube.Error

	return errors.As(err, &response) && response.Code == http.StatusConflict
}

func domainError(response http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errDomainConflict), errors.Is(err, errDomainSwitchPending):
		http.Error(response, err.Error(), http.StatusConflict)
	case errors.Is(err, errDomainUnverified):
		http.Error(response, err.Error(), http.StatusForbidden)
	default:
		kubeError(response, fmt.Errorf("domain operation: %w", err))
	}
}

func (s server) applyDomainAware(
	ctx context.Context,
	response http.ResponseWriter,
	request *http.Request,
	release api.ReleaseRequest,
) {
	name := request.PathValue("name")
	current, err := s.lookup(ctx, name)
	create := missingDomain(err)
	if err != nil && !create {
		kubeError(response, err)

		return
	}

	if release.Source.Repository != "" && current.Spec.Source.Repository != "" &&
		release.Source.Repository != current.Spec.Source.Repository {
		http.Error(response, "Service belongs to a different repository", http.StatusConflict)

		return
	}

	err = s.prepareReleaseDomain(ctx, request, &release, current)
	if err != nil {
		domainError(response, err)

		return
	}

	if release.ResourceVersion != "" &&
		release.ResourceVersion != current.Metadata.ResourceVersion {
		http.Error(
			response,
			"Service changed. Retry with its current configuration",
			http.StatusConflict,
		)

		return
	}

	service, err := s.writeDomainAwareRelease(ctx, name, release, current, create)
	if err != nil {
		kubeError(response, err)

		return
	}

	writeJSON(response, service)
}

func (s server) prepareReleaseDomain(
	ctx context.Context, request *http.Request, release *api.ReleaseRequest, current api.Service,
) error {
	release.DomainRetirement = current.Spec.DomainRetirement
	if request.Method == http.MethodPost {
		release.Domain = current.Spec.Domain
	}

	if release.Domain != "" {
		err := s.checkDomain(ctx, request, release.Domain)
		if err != nil {
			return err
		}
	}

	if current.Spec.Domain == "" || release.Domain == current.Spec.Domain {
		return nil
	}

	if current.Spec.DomainRetirement.BindingUID != current.Status.RetiredDomainUID {
		return errDomainSwitchPending
	}

	err := s.checkDomain(ctx, request, current.Spec.Domain)
	if err != nil {
		return err
	}

	binding, err := s.readDomainRecord(ctx, api.DomainKey("bound", current.Spec.Domain))
	if err != nil {
		return err
	}

	release.DomainRetirement = api.DomainRetirement{
		Domain: current.Spec.Domain, BindingUID: binding.Metadata.UID, Route: current.DomainRoute(),
	}

	return nil
}

func (s server) writeDomainAwareRelease(
	ctx context.Context,
	name string,
	release api.ReleaseRequest,
	current api.Service,
	create bool,
) (api.Service, error) {
	if !create {
		return s.updateRelease(ctx, name, release, current)
	}

	desired := api.NewDesiredService(name, release)
	var service api.Service
	err := s.client.DoContext(ctx, http.MethodPost, s.servicesPath()+"?fieldManager=kosm-cli",
		"application/json", desired, &service)
	if err != nil {
		return service, fmt.Errorf("create release: %w", err)
	}

	return service, nil
}

func (s server) updateRelease(
	ctx context.Context,
	name string,
	release api.ReleaseRequest,
	current api.Service,
) (api.Service, error) {
	const attempts = 3

	var service api.Service
	var err error
	for range attempts {
		patch := api.NewReleasePatch(current.Metadata.ResourceVersion, release.Spec)
		err = s.client.DoContext(ctx, http.MethodPatch, s.servicePath(name),
			"application/merge-patch+json", patch, &service)
		if !conflictingDomain(err) || release.ResourceVersion != "" {
			break
		}

		latest, lookupErr := s.lookup(ctx, name)
		if lookupErr != nil || latest.Metadata.UID != current.Metadata.UID ||
			latest.Spec != current.Spec {
			break
		}

		current = latest
	}

	if err != nil {
		return service, fmt.Errorf("update release: %w", err)
	}

	return service, nil
}

func (s server) checkDomain(ctx context.Context, request *http.Request, domain string) error {
	if len(s.domainNS) == 0 || !validCustomDomain(domain) {
		return errDomainUnverified
	}

	binding, err := s.readDomain(ctx, api.DomainKey("bound", domain))
	if missingDomain(err) {
		return errDomainUnverified
	}

	if err != nil {
		return err
	}

	claim := api.DomainClaim{
		Domain:  domain,
		Service: request.PathValue("name"),
		Subject: requestSubject(request),
		Token:   "",
	}
	if !sameDomainOwner(binding, claim) {
		return errDomainConflict
	}

	return nil
}
