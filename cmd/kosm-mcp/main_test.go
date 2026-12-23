package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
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
		Resource string `json:"resource"`
	}
	err := json.Unmarshal(response.Body.Bytes(), &result)
	if err != nil || response.Code != http.StatusOK || result.Resource != origin+mcpPath {
		t.Fatalf("unexpected protected resource metadata: %s (%v)", response.Body.String(), err)
	}
}

func TestAuthenticatedMCPToolCallsKosm(t *testing.T) {
	t.Parallel()

	const origin = "https://mcp.example.com"
	config := configuration{origin: origin, issuer: origin, api: "", clientID: "", keyFile: ""}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	if err != nil {
		t.Fatal(err)
	}

	rawToken := testMCPToken(t, signer, origin, origin+mcpPath)
	upstream := testKosmAPI(t, rawToken)
	defer upstream.Close()

	var oidcConfig oidc.Config
	oidcConfig.ClientID = origin + mcpPath
	keySet := oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}
	broker := oauthBroker{
		client:   upstream.Client(),
		verifier: oidc.NewVerifier(origin, &keySet, &oidcConfig),
		signer:   signer,
		endpoint: upstream.URL + "/token",
		clientID: "test",
		resource: origin + mcpPath,
	}
	platform := platformClient{endpoint: upstream.URL, client: upstream.Client(), broker: broker}
	request := httptest.NewRequestWithContext(
		t.Context(),
		http.MethodPost,
		origin+mcpPath,
		strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_services","arguments":{}}}`,
		),
	)
	request.Header.Set("Authorization", "Bearer "+rawToken)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	response := httptest.NewRecorder()

	mcpRoutes(config, platform).ServeHTTP(response, request)

	if response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), "fixture-service") {
		t.Fatalf("unexpected tool response: %d %s", response.Code, response.Body.String())
	}
}

func testMCPToken(t *testing.T, signer jose.Signer, issuer, resource string) string {
	t.Helper()

	var claims jwt.Claims
	claims.Subject, claims.Issuer = "developer", issuer
	claims.Audience = jwt.Audience{resource}
	claims.Expiry = jwt.NewNumericDate(time.Now().Add(time.Minute))
	rawToken, err := jwt.Signed(signer).
		Claims(claims).
		Claims(map[string]any{"scope": toolScope}).
		Serialize()
	if err != nil {
		t.Fatal(err)
	}

	return rawToken
}

func testKosmAPI(t *testing.T, mcpToken string) *httptest.Server {
	t.Helper()

	const kosmToken = "authentik-token"
	routes := http.NewServeMux()
	routes.HandleFunc("POST /token", func(response http.ResponseWriter, request *http.Request) {
		if request.FormValue("subject_token") != mcpToken ||
			request.FormValue("client_assertion") == "" {
			http.Error(response, "missing OAuth credentials", http.StatusBadRequest)

			return
		}

		_, _ = fmt.Fprintf(response, `{"access_token":%q}`, kosmToken)
	})
	routes.HandleFunc(
		"GET /v1/services",
		func(response http.ResponseWriter, request *http.Request) {
			if request.Header.Get("Authorization") != "Bearer "+kosmToken {
				http.Error(response, "expected Authentik token", http.StatusUnauthorized)

				return
			}

			_, _ = fmt.Fprint(response, `[{"name":"fixture-service"}]`)
		},
	)

	return httptest.NewServer(routes)
}
