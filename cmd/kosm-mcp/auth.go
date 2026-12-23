package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

const (
	mcpCredential      = "authorization"
	oauthAccessTypeURI = "urn:ietf:params:oauth:token-type:access_token"
)

var (
	errResourceKey   = errors.New("invalid OAuth resource private key")
	errUpstreamLogin = errors.New(
		"Kosm sign-in is unavailable; reconnect the MCP client and try again",
	)
)

type oauthBroker struct {
	client   *http.Client
	verifier *oidc.IDTokenVerifier
	signer   jose.Signer
	endpoint string
	clientID string
	resource string
}

func (b oauthBroker) verify(
	ctx context.Context,
	raw string,
	_ *http.Request,
) (*auth.TokenInfo, error) {
	request, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()

	token, err := b.verifier.Verify(request, raw)
	if err != nil || token.Subject == "" {
		return nil, auth.ErrInvalidToken
	}

	var claims struct {
		Scope string `json:"scope"`
	}
	err = token.Claims(&claims)
	if err != nil {
		return nil, auth.ErrInvalidToken
	}

	return &auth.TokenInfo{
		Scopes: strings.Fields(claims.Scope), Expiration: token.Expiry, UserID: token.Subject,
		Extra: map[string]any{mcpCredential: raw},
	}, nil
}

func (b oauthBroker) exchange(ctx context.Context, token string) (string, error) {
	request, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()

	assertion, err := b.assertion()
	if err != nil {
		return "", err
	}

	form := url.Values{
		"grant_type":            {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"subject_token":         {token},
		"subject_token_type":    {oauthAccessTypeURI},
		"requested_token_type":  {oauthAccessTypeURI},
		"client_id":             {b.clientID},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {assertion},
		"resource":              {b.resource},
	}
	req, err := http.NewRequestWithContext(
		request,
		http.MethodPost,
		b.endpoint,
		strings.NewReader(form.Encode()),
	)
	if err != nil {
		return "", errUpstreamLogin
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := b.client.Do(req)
	if err != nil {
		return "", errUpstreamLogin
	}

	defer func() { _ = response.Body.Close() }()

	var result map[string]any
	err = json.NewDecoder(io.LimitReader(response.Body, requestLimit)).Decode(&result)
	access, _ := result["access_token"].(string)
	if err != nil || response.StatusCode != http.StatusOK || access == "" {
		return "", errUpstreamLogin
	}

	return access, nil
}

func (b oauthBroker) assertion() (string, error) {
	var id [16]byte
	rand.Read(id[:])
	now := time.Now()

	var claims jwt.Claims
	claims.ID = hex.EncodeToString(id[:])
	claims.Issuer, claims.Subject = b.clientID, b.clientID
	claims.Audience = jwt.Audience{b.endpoint}
	claims.IssuedAt = jwt.NewNumericDate(now)
	claims.Expiry = jwt.NewNumericDate(now.Add(time.Minute))

	assertion, err := jwt.Signed(b.signer).Claims(claims).Serialize()
	if err != nil {
		return "", fmt.Errorf("sign OAuth resource assertion: %w", err)
	}

	return assertion, nil
}

func loadCredential(path string) (*resourceSigner, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read OAuth resource credential: %w", err)
	}

	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errResourceKey
	}

	key, err := parseRSA(block)
	if err != nil {
		return nil, err
	}

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	if err != nil {
		return nil, fmt.Errorf("configure OAuth resource signer: %w", err)
	}

	return &resourceSigner{Signer: signer}, nil
}

type resourceSigner struct{ jose.Signer }

func parseRSA(block *pem.Block) (*rsa.PrivateKey, error) {
	if block.Type == "RSA PRIVATE KEY" {
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, errResourceKey
		}

		return key, nil
	}

	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	key, ok := parsed.(*rsa.PrivateKey)
	if err != nil || !ok {
		return nil, errResourceKey
	}

	return key, nil
}
