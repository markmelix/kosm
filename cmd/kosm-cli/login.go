package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/markmelix/kosm/internal/api"
	"golang.org/x/oauth2"
)

const callbackURL = "http://127.0.0.1:43873/callback"

var (
	errOIDCConfig     = errors.New("the API returned invalid OIDC configuration")
	errCodeExchange   = errors.New("could not exchange the authorization code with Authentik")
	errSignInResponse = errors.New("invalid sign-in response from Authentik")
	errSignInDenied   = errors.New("sign-in was denied")
)

func login(ctx context.Context, endpoint string) error {
	const loginTimeout = 5 * time.Minute
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()

	client := remoteClient{endpoint: endpoint, token: "", useSession: false}
	config, provider, err := discoverLogin(ctx, client)
	if err != nil {
		return err
	}

	token, err := signIn(ctx, config, provider)
	if err != nil {
		return err
	}

	client.token = token.AccessToken
	err = client.json(ctx, http.MethodGet, "/v1/session", nil, nil)
	if err != nil {
		return err
	}

	current := session{
		Endpoint:     endpoint,
		AccessToken:  token.AccessToken,
		Expiry:       token.Expiry,
		RefreshToken: token.RefreshToken,
		TokenURL:     config.Endpoint.TokenURL,
		ClientID:     config.ClientID,
	}
	err = saveSession(ctx, current)
	if err != nil {
		return err
	}

	if current.RefreshToken == "" {
		_, _ = fmt.Fprintln(os.Stderr, "The identity provider did not grant session refresh.")
	}

	_, _ = fmt.Fprintln(os.Stdout, "Signed in")

	return nil
}

func discoverLogin(
	ctx context.Context,
	client remoteClient,
) (oauth2.Config, *oidc.Provider, error) {
	var settings api.LoginConfig
	err := client.json(ctx, http.MethodGet, "/v1/login", nil, &settings)
	if err != nil {
		return oauth2.Config{}, nil, err
	}

	if !httpsURL(settings.Issuer) || settings.ClientID == "" {
		return oauth2.Config{}, nil, errOIDCConfig
	}

	provider, err := oidc.NewProvider(ctx, settings.Issuer)
	if err != nil {
		return oauth2.Config{}, nil, fmt.Errorf("discover identity provider: %w", err)
	}

	config, err := loginConfig(provider, settings.ClientID)

	return config, provider, err
}

func loginConfig(provider *oidc.Provider, clientID string) (oauth2.Config, error) {
	const offlineAccess = "offline_access"
	var discovery map[string]json.RawMessage
	err := provider.Claims(&discovery)
	if err != nil {
		return oauth2.Config{}, fmt.Errorf("read identity provider configuration: %w", err)
	}

	var scopes []string
	if supported, ok := discovery["scopes_supported"]; ok {
		err = json.Unmarshal(supported, &scopes)
		if err != nil {
			return oauth2.Config{}, fmt.Errorf("read identity provider scopes: %w", err)
		}
	}

	config := tokenConfig(clientID, provider.Endpoint().TokenURL)
	config.Endpoint.AuthURL = provider.Endpoint().AuthURL
	config.RedirectURL = callbackURL
	config.Scopes = []string{oidc.ScopeOpenID, "profile"}

	if len(scopes) == 0 || slices.Contains(scopes, offlineAccess) {
		config.Scopes = append(config.Scopes, offlineAccess)
	}

	if !httpsURL(config.Endpoint.AuthURL) || !httpsURL(config.Endpoint.TokenURL) {
		return oauth2.Config{}, errOIDCConfig
	}

	return config, nil
}

const httpsScheme = "https"

func httpsURL(raw string) bool {
	address, err := url.Parse(raw)

	return err == nil && address.Scheme == httpsScheme && address.Hostname() != "" &&
		address.User == nil && address.Fragment == ""
}

func signIn(
	ctx context.Context,
	config oauth2.Config,
	provider *oidc.Provider,
) (*oauth2.Token, error) {
	code, verifier, nonce, err := authorizationCode(ctx, config)
	if err != nil {
		return nil, err
	}

	token, err := config.Exchange(tokenRequestContext(ctx), code, oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, errCodeExchange
	}

	rawID, _ := token.Extra("id_token").(string)
	var verification oidc.Config
	verification.ClientID = config.ClientID
	id, err := provider.Verifier(&verification).Verify(ctx, rawID)
	if err != nil || id.Nonce != nonce || token.AccessToken == "" {
		return nil, errSignInResponse
	}

	return token, nil
}

func authorizationCode(ctx context.Context, config oauth2.Config) (string, string, string, error) {
	var random [64]byte
	rand.Read(random[:])

	state := hex.EncodeToString(random[:32])
	nonce := hex.EncodeToString(random[32:])
	verifier := oauth2.GenerateVerifier()

	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(ctx, "tcp4", "127.0.0.1:43873")
	if err != nil {
		return "", "", "", fmt.Errorf("open the local sign-in callback: %w", err)
	}

	codes := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /callback", func(response http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("state") != state {
			http.Error(response, "Invalid sign-in callback", http.StatusBadRequest)

			return
		}

		code := query.Get("code")
		if code == "" {
			http.Error(response, "Authentik did not authorize this sign-in", http.StatusForbidden)
		} else {
			_, _ = fmt.Fprintln(response, "Return to the terminal to finish signing in.")
		}

		select {
		case codes <- code:
		default:
		}
	})

	const callbackHeaderTimeout = 5 * time.Second
	var server http.Server
	server.Handler = mux
	server.ReadHeaderTimeout = callbackHeaderTimeout
	defer finishCallback(ctx, &server)

	go func() { _ = server.Serve(listener) }()

	address := config.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce))
	_, _ = fmt.Fprintf(os.Stdout, "Open this URL to sign in:\n%s\n", address)
	launchSignInBrowser(ctx, address)

	select {
	case code := <-codes:
		if code == "" {
			return "", "", "", errSignInDenied
		}

		return code, verifier, nonce, nil
	case <-ctx.Done():
		return "", "", "", fmt.Errorf("wait for sign-in callback: %w", ctx.Err())
	}
}

func finishCallback(ctx context.Context, server *http.Server) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()

	if server.Shutdown(ctx) != nil {
		_ = server.Close()
	}
}

func launchSignInBrowser(ctx context.Context, address string) {
	command := browserCommand(ctx)
	command.Args = append(command.Args, address)

	err := command.Start()
	if err != nil {
		return
	}

	go func() { _ = command.Wait() }()
}
