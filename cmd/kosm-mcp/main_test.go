package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemoteMCPRequiresOAuth(t *testing.T) {
	t.Parallel()

	const origin = "https://mcp.example.com"
	config := configuration{origin: origin, issuer: origin, api: "", clientID: "", keyFile: ""}
	routes := mcpRoutes(config, platformClient{})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, origin+mcpPath, nil)
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, request)

	if response.Code != http.StatusUnauthorized ||
		!strings.Contains(response.Header().Get("WWW-Authenticate"), origin+metadataPath) {
		t.Fatalf("unexpected OAuth challenge: %d %v", response.Code, response.Header())
	}
}

func TestRemoteMCPDiscovery(t *testing.T) {
	t.Parallel()

	const origin = "https://mcp.example.com"
	config := configuration{origin: origin, issuer: origin, api: "", clientID: "", keyFile: ""}
	routes := mcpRoutes(config, platformClient{})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodGet, origin+metadataPath, nil)
	response := httptest.NewRecorder()
	routes.ServeHTTP(response, request)

	var result struct {
		Resource string
	}
	err := json.Unmarshal(response.Body.Bytes(), &result)
	if err != nil || response.Code != http.StatusOK || result.Resource != origin+mcpPath {
		t.Fatalf("unexpected protected resource metadata: %s (%v)", response.Body.String(), err)
	}
}
