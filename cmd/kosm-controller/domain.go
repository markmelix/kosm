package main

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
)

func (c controller) domainState(
	service api.Service,
	status *api.Status,
	base, message string,
) (string, string) {
	phase := phaseReady
	if service.Spec.Domain != "" {
		phase, message = c.certificateState(service.DomainRoute()+"-tls", base)
	}
	retired := service.Spec.DomainRetirement
	if phase != phaseReady || retired.BindingUID == status.RetiredDomainUID {
		return phase, message
	}

	err := c.retireCustomDomain(service, base, retired)
	if err != nil {
		return phaseProgressing, fmt.Sprintf("Waiting to release the previous domain: %v", err)
	}

	status.RetiredDomainUID = retired.BindingUID

	return phase, message
}

func (c controller) retireCustomDomain(
	service api.Service,
	base string,
	retired api.DomainRetirement,
) error {
	ingress := "/apis/networking.k8s.io/v1" + base + "/ingresses/" + retired.Route
	err := c.deleteDomainResource(ingress, "")
	if err != nil {
		return err
	}

	path := "/apis/" + api.Version + base + "/" + api.DomainResource
	bindingPath := path + "/" + api.DomainKey("bound", retired.Domain)
	var binding api.DomainRecord
	err = c.client.Do(http.MethodGet, bindingPath, "", nil, &binding)
	if absentDomainResource(err) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("read previous domain: %w", err)
	}

	if binding.Metadata.UID != retired.BindingUID {
		return nil
	}

	challenge := api.DomainKey(
		"pending",
		retired.Domain,
		binding.Spec.Subject,
		service.Metadata.Name,
	)
	err = c.deleteDomainResource(path+"/"+challenge, "")
	if err != nil {
		return err
	}

	return c.deleteDomainResource(bindingPath, retired.BindingUID)
}

func (c controller) deleteDomainResource(path, uid string) error {
	var input any
	if uid != "" {
		input = map[string]any{"preconditions": map[string]string{"uid": uid}}
	}

	err := c.client.Do(http.MethodDelete, path, "application/json", input, nil)
	if err != nil && !absentDomainResource(err) {
		return fmt.Errorf("delete previous domain resource: %w", err)
	}

	return nil
}

func absentDomainResource(err error) bool {
	var response *kube.Error

	return errors.As(err, &response) && response.Code == http.StatusNotFound
}
