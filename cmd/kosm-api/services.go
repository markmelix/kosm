package main

import (
	"cmp"
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/markmelix/kosm/internal/api"
)

func (s server) list(response http.ResponseWriter, r *http.Request) {
	const listTimeout = 15 * time.Second

	ctx, cancel := context.WithTimeout(r.Context(), listTimeout)
	defer cancel()

	var resources struct {
		Items []api.Service `json:"items"`
	}

	err := s.client.DoContext(ctx, http.MethodGet, s.servicesPath(), "", nil, &resources)
	if err != nil {
		kubeError(response, err)

		return
	}

	services := make([]api.ServiceSummary, 0, len(resources.Items))
	for _, service := range resources.Items {
		services = append(services, api.ServiceSummary{
			Name:  service.Metadata.Name,
			Phase: service.Phase(),
			URL:   service.Status.URL,
		})
	}

	slices.SortFunc(services, func(a, b api.ServiceSummary) int {
		return cmp.Compare(a.Name, b.Name)
	})

	writeJSON(response, services)
}

func (s server) servicesPath() string {
	return "/apis/" + api.Version + "/namespaces/" + s.namespace + "/" + api.Resource
}

func (s server) servicePath(name string) string {
	return s.servicesPath() + "/" + name
}

func (s server) lookup(ctx context.Context, name string) (api.Service, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var service api.Service
	err := s.client.DoContext(ctx, http.MethodGet, s.servicePath(name), "", nil, &service)

	return service, err
}

func (s server) get(w http.ResponseWriter, r *http.Request) {
	service, err := s.lookup(r.Context(), r.PathValue("name"))
	if err != nil {
		kubeError(w, err)

		return
	}

	writeJSON(w, service)
}

func (s server) apply(w http.ResponseWriter, r *http.Request, release api.ReleaseRequest) {
	name := r.PathValue("name")
	if !s.allowed(release.Spec) {
		http.Error(w, "Invalid or unavailable PostgreSQL target", http.StatusBadRequest)

		return
	}

	if release.Port < 1 || release.Port > 65535 ||
		!api.ValidImage(release.Image, s.registry, name) {
		http.Error(
			w,
			"Invalid port or image. Use the service's Harbor repository and a SHA-256 digest",
			http.StatusBadRequest,
		)

		return
	}

	const applyTimeout = 15 * time.Second
	ctx, cancel := context.WithTimeout(r.Context(), applyTimeout)
	defer cancel()

	s.applyDomainAware(ctx, w, r, release)
}

func (s server) allowed(spec api.Spec) bool {
	return (!spec.PostgresPaused || spec.Postgres != "") &&
		api.ValidPostgres(spec.Postgres, spec.Retention) &&
		(spec.Postgres == "" || slices.Contains(s.clusters, spec.Postgres))
}

func (s server) destroy(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	name := r.PathValue("name")
	service, err := s.lookup(ctx, name)
	if err == nil && service.Spec.DomainRetirement.BindingUID != service.Status.RetiredDomainUID {
		domainError(w, errDomainSwitchPending)

		return
	}

	if err == nil && service.Spec.Domain != "" {
		claimErr := s.checkDomain(ctx, r, service.Spec.Domain)
		if claimErr != nil {
			domainError(w, claimErr)

			return
		}
	}

	if err == nil {
		options := map[string]any{
			"propagationPolicy": "Foreground",
			"preconditions": map[string]string{
				"uid":             service.Metadata.UID,
				"resourceVersion": service.Metadata.ResourceVersion,
			},
		}
		err = s.client.DoContext(
			ctx,
			http.MethodDelete,
			s.servicePath(name),
			"application/json",
			options,
			nil,
		)
	}

	if err != nil {
		kubeError(w, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (s server) logs(w http.ResponseWriter, r *http.Request) {
	options, valid := logOptions(r.URL.Query())
	if !valid {
		http.Error(
			w,
			"Set follow to true or false and tailLines to a value from 1 to 1000",
			http.StatusBadRequest,
		)

		return
	}

	service, err := s.lookup(r.Context(), r.PathValue("name"))
	if err != nil {
		kubeError(w, err)

		return
	}

	base := "/api/v1/namespaces/" + s.namespace + "/pods"
	type pod struct {
		Metadata struct {
			Name              string
			CreationTimestamp string
		}
	}
	var pods struct{ Items []pod }
	listCtx, listCancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer listCancel()
	query := url.Values{"labelSelector": {api.OwnerLabel + "=" + service.Metadata.UID}}
	err = s.client.DoContext(
		listCtx,
		http.MethodGet,
		base+"?"+query.Encode(),
		"",
		nil,
		&pods,
	)
	if err != nil {
		kubeError(w, err)

		return
	}

	if len(pods.Items) == 0 {
		http.Error(w, "No application pods yet", http.StatusNotFound)

		return
	}

	latest := slices.MaxFunc(
		pods.Items,
		func(a, b pod) int { return strings.Compare(a.Metadata.CreationTimestamp, b.Metadata.CreationTimestamp) },
	)
	if latest.Metadata.Name == "" {
		http.Error(w, "No application logs yet", http.StatusNotFound)

		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()

	body, err := s.client.Request(
		ctx,
		http.MethodGet,
		base+"/"+latest.Metadata.Name+"/log?"+options.Encode(),
		"",
		nil,
	)
	if err != nil {
		kubeError(w, err)

		return
	}

	defer body.Close()

	streamPodLogs(w, body)
}

func logOptions(query url.Values) (url.Values, bool) {
	const (
		defaultLines = 100
		maxLines     = 1000
	)

	follow := query.Get("follow")
	switch follow {
	case "":
		follow = "true"
	case "true", "false":
	default:
		return nil, false
	}

	lines := defaultLines
	if raw := query.Get("tailLines"); raw != "" {
		var err error
		lines, err = strconv.Atoi(raw)
		if err != nil || lines < 1 || lines > maxLines {
			return nil, false
		}
	}

	return url.Values{
		"container": {"app"},
		"follow":    {follow},
		"tailLines": {strconv.Itoa(lines)},
	}, true
}

func streamPodLogs(response http.ResponseWriter, body io.Reader) {
	response.Header().Set("Content-Type", "text/plain; charset=utf-8")
	response.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(response)
	_ = controller.Flush()
	buffer := make([]byte, 4096)

	for {
		n, readErr := body.Read(buffer)
		if n > 0 {
			_, err := response.Write(buffer[:n])
			if err != nil {
				return
			}

			_ = controller.Flush()
		}

		if readErr != nil {
			return
		}
	}
}
