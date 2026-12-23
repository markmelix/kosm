// Package main exposes the Kosm platform as an authenticated remote MCP server.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

const (
	mcpPath      = "/mcp"
	metadataPath = "/.well-known/oauth-protected-resource/mcp"
	toolScope    = "kosm"
	requestLimit = 64 << 10
	httpTimeout  = 15 * time.Second
	buildTimeout = 11 * time.Minute
)

var errConfiguration = errors.New("configure the MCP origin, OAuth issuer and resource credential")

type configuration struct {
	origin   string
	issuer   string
	api      string
	clientID string
	keyFile  string
}

func main() {
	config := configuration{
		origin: os.Getenv("KOSM_MCP_ORIGIN"), issuer: os.Getenv("KOSM_MCP_OAUTH_ISSUER"),
		api: os.Getenv("KOSM_API_URL"), clientID: os.Getenv("KOSM_MCP_OAUTH_CLIENT_ID"),
		keyFile: os.Getenv("KOSM_MCP_OAUTH_KEY_FILE"),
	}
	handler, err := configure(config)
	if err != nil {
		log.Fatal(err)
	}

	var server http.Server
	server.Addr = ":8080"
	server.Handler = handler
	server.ReadHeaderTimeout = httpTimeout
	server.IdleTimeout = time.Minute
	server.MaxHeaderBytes = requestLimit

	log.Fatal(server.ListenAndServe())
}

func configure(config configuration) (*http.ServeMux, error) {
	if !validOrigin(config.origin) || !validOrigin(config.issuer) || !validOrigin(config.api) ||
		config.clientID == "" || config.keyFile == "" {
		return nil, errConfiguration
	}

	credential, err := loadCredential(config.keyFile)
	if err != nil {
		return nil, err
	}

	var transport http.Client
	transport.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resource := config.origin + mcpPath
	var verifierConfig oidc.Config
	verifierConfig.ClientID = resource
	oauthHTTP := transport
	oauthHTTP.Timeout = httpTimeout
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), &oauthHTTP),
		config.issuer+"/.well-known/jwks.json")
	identity := oidc.NewVerifier(config.issuer, keys, &verifierConfig)
	broker := oauthBroker{
		client: &oauthHTTP, verifier: identity, signer: credential,
		endpoint: config.issuer + "/token", clientID: config.clientID, resource: resource,
	}
	platform := platformClient{endpoint: config.api, client: &transport, broker: broker}

	return mcpRoutes(config, platform), nil
}

func mcpRoutes(config configuration, platform platformClient) *http.ServeMux {
	tools := newToolServer(platform)

	var options mcp.StreamableHTTPOptions
	options.Stateless = true
	options.JSONResponse = true
	handler := mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return tools },
		&options,
	)

	var protection auth.RequireBearerTokenOptions
	protection.ResourceMetadataURL = config.origin + metadataPath
	protection.Scopes = []string{toolScope}
	protected := auth.RequireBearerToken(platform.broker.verify, &protection)(handler)

	var metadata oauthex.ProtectedResourceMetadata
	metadata.Resource = config.origin + mcpPath
	metadata.AuthorizationServers = []string{config.issuer}
	metadata.ScopesSupported = []string{toolScope}
	metadata.BearerMethodsSupported = []string{"header"}

	routes := http.NewServeMux()
	routes.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	routes.Handle("GET "+metadataPath, auth.ProtectedResourceMetadataHandler(&metadata))
	routes.Handle(
		mcpPath,
		http.MaxBytesHandler(
			http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				origin := request.Header.Get("Origin")
				if origin != "" && origin != config.origin {
					http.Error(response, "Origin is not allowed", http.StatusForbidden)

					return
				}

				protected.ServeHTTP(response, request)
			}),
			requestLimit,
		),
	)

	return routes
}

func validOrigin(raw string) bool {
	endpoint, err := url.Parse(raw)

	return err == nil && endpoint.Scheme == "https" && endpoint.Host != "" &&
		endpoint.User == nil && endpoint.RequestURI() == "/" &&
		raw == "https://"+endpoint.Host
}
