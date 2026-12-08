package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

func TestSandboxAuthorization(t *testing.T) {
	const issuer = "https://issuer.example/"
	const audience = "kosm-cli"
	const group = "kosm-developers"

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	if err != nil {
		t.Fatal(err)
	}

	s := server{
		group: group,
		verifier: oidc.NewVerifier(issuer, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&key.PublicKey}}, &oidc.Config{
			ClientID: audience, SupportedSigningAlgs: []string{oidc.RS256},
		}),
	}
	handler := s.authorize(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	for _, test := range []struct {
		name, audience, group string
		expiry                time.Duration
		status                int
	}{
		{"allowed", audience, group, time.Minute, http.StatusNoContent},
		{"wrong audience", "other", group, time.Minute, http.StatusUnauthorized},
		{"expired", audience, group, -time.Minute, http.StatusUnauthorized},
		{"wrong group", audience, "other", time.Minute, http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			token, err := jwt.Signed(signer).Claims(jwt.Claims{
				Issuer: issuer, Subject: "developer", Audience: jwt.Audience{test.audience},
				Expiry: jwt.NewNumericDate(time.Now().Add(test.expiry)),
			}).Claims(map[string]any{"groups": []string{test.group}}).Serialize()
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, "/v1/session", nil)
			request.Header.Set("Authorization", "Bearer "+token)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("Got %d, want %d", response.Code, test.status)
			}
		})
	}
}
