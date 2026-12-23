// Package main serves authenticated builds and deployment operations through the Kosm API.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/kube"
)

var errConfiguration = errors.New(
	"configure the HTTPS OIDC issuer, client ID, group, namespace, registry and TCP BuildKit endpoint",
)

type server struct {
	github    githubSource
	clusters  []string
	domainNS  []string
	client    *kube.Client
	provider  *oidc.Provider
	verifier  *oidc.IDTokenVerifier
	login     api.LoginConfig
	group     string
	namespace string
	registry  string
	builder   string
	builds    chan struct{}
}

func main() {
	platform := serverFromEnv()
	err := platform.configure()
	if err != nil {
		log.Fatal(err)
	}

	serve(platform.routes())
}

func serverFromEnv() server {
	return server{
		client:   nil,
		github:   githubSource{},
		provider: nil,
		verifier: nil,
		domainNS: strings.Fields(os.Getenv("KOSM_DOMAIN_NAMESERVERS")),
		clusters: strings.Split(os.Getenv("KOSM_POSTGRES_CLUSTERS"), ","),
		login: api.LoginConfig{
			Issuer:   os.Getenv("KOSM_OIDC_ISSUER"),
			ClientID: os.Getenv("KOSM_OIDC_CLIENT_ID"),
		},
		group:     os.Getenv("KOSM_OIDC_GROUP"),
		namespace: os.Getenv("KOSM_NAMESPACE"),
		registry:  strings.TrimSuffix(os.Getenv("KOSM_IMAGE_PREFIX"), "/"),
		builder:   os.Getenv("KOSM_BUILDKIT_ADDR"),
		builds:    make(chan struct{}, 1),
	}
}

func (s server) routes() *http.ServeMux {
	routes := http.NewServeMux()
	routes.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	routes.HandleFunc("GET /v1/login", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, s.login)
	})
	routes.HandleFunc("GET /v1/session", s.authorize(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	routes.HandleFunc("GET /v1/public-domains", s.publicDomains)
	routes.HandleFunc("PUT /v1/services/{name}/domain", s.authorize(s.prepareDomain))
	routes.HandleFunc("GET "+api.ServicesPath, s.authorize(s.list))
	routes.HandleFunc("GET /v1/services/{name}", s.authorize(s.get))
	routes.HandleFunc("POST /v1/services/{name}/deploy", s.authorize(s.deployGit))
	routes.HandleFunc("POST /v1/services/{name}/rollback", s.authorize(s.rollbackRelease))
	routes.HandleFunc("POST /v1/builds/{name}", s.authorize(s.buildArtifact))
	routes.HandleFunc("DELETE /v1/services/{name}", s.authorize(s.destroy))
	routes.HandleFunc("GET /v1/services/{name}/logs", s.authorize(s.logs))

	return routes
}

func serve(routes *http.ServeMux) {
	log.Print("Listening on :8080")
	log.Fatal((&http.Server{
		Addr: ":8080", Handler: routes, ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10,
	}).ListenAndServe())
}

func (s *server) configure() error {
	if !strings.HasPrefix(s.login.Issuer, "https://") || s.login.ClientID == "" || s.group == "" ||
		s.namespace == "" || s.registry == "" || !strings.HasPrefix(s.builder, "tcp://") {
		return errConfiguration
	}

	var err error
	s.github, err = configureGitHub()
	if err != nil {
		return err
	}

	s.client, err = kube.InCluster()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	s.provider, err = oidc.NewProvider(ctx, s.login.Issuer)
	if err != nil {
		return err
	}

	s.verifier = s.provider.Verifier(
		verifierConfig(s.login.ClientID),
	)

	return nil
}

func (s server) authorize(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		value := r.Header.Get("Authorization")
		kind, token, ok := strings.Cut(value, " ")
		if !ok || !strings.EqualFold(kind, "Bearer") || token == "" {
			http.Error(w, "Run kosm login", http.StatusUnauthorized)

			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		id, err := s.verifier.Verify(ctx, token)
		if err != nil || id.Subject == "" {
			http.Error(w, "Invalid or expired session. Run kosm login", http.StatusUnauthorized)

			return
		}

		var claims struct {
			Groups []string `json:"groups"`
		}
		if err := id.Claims(&claims); err != nil || !slices.Contains(claims.Groups, s.group) {
			http.Error(w, "Kosm sandbox access is required", http.StatusForbidden)

			return
		}

		if name := r.PathValue("name"); name != "" && !api.ValidName(name) {
			http.Error(w, "Invalid service name", http.StatusBadRequest)

			return
		}

		next(
			w,
			r.WithContext(
				context.WithValue(r.Context(), domainSubject{}, id.Issuer+"\n"+id.Subject),
			),
		)
	}
}

func writeJSON(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("Write response: %v", err)
	}
}

func kubeError(w http.ResponseWriter, err error) {
	var apiError *kube.Error
	if errors.As(err, &apiError) {
		switch apiError.Code {
		case http.StatusNotFound:
			http.Error(w, "Service not found", apiError.Code)

			return
		case http.StatusConflict:
			http.Error(w, "Service changed. Retry with its current configuration", apiError.Code)

			return
		}
	}

	log.Print(fmt.Errorf("service operation: %w", err))
	http.Error(w, "Kubernetes request failed", http.StatusBadGateway)
}

func verifierConfig(clientID string) *oidc.Config {
	var config oidc.Config
	config.ClientID = clientID
	config.SupportedSigningAlgs = []string{oidc.RS256}

	return &config
}
