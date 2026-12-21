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
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/markmelix/kosm/internal/api"
	"golang.org/x/oauth2"
)

const privateDirMode = 0o700

const callbackURL = "http://127.0.0.1:43873/callback"

var (
	errOIDCConfig     = errors.New("the API returned invalid OIDC configuration")
	errCodeExchange   = errors.New("could not exchange the authorization code with Authentik")
	errSignInResponse = errors.New("invalid sign-in response from Authentik")
	errSignInDenied   = errors.New("sign-in was denied")
	errSessionMissing = errors.New("run kosm login first")
	errSessionExpired = errors.New("run kosm login to start a new session")
)

type session struct {
	Endpoint    string
	AccessToken string
	Expiry      time.Time
}

func login(ctx context.Context, endpoint string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()

	var settings api.LoginConfig
	client := remoteClient{endpoint: endpoint}
	if err := client.json(ctx, http.MethodGet, "/v1/login", nil, &settings); err != nil {
		return err
	}

	if !strings.HasPrefix(settings.Issuer, "https://") || settings.ClientID == "" {
		return errOIDCConfig
	}

	provider, err := oidc.NewProvider(ctx, settings.Issuer)
	if err != nil {
		return err
	}

	config := oauth2.Config{
		ClientID: settings.ClientID, Endpoint: provider.Endpoint(), RedirectURL: callbackURL,
		Scopes: []string{oidc.ScopeOpenID, "profile"},
	}
	config.Endpoint.AuthStyle = oauth2.AuthStyleInParams

	code, verifier, nonce, err := authorizationCode(ctx, config)
	if err != nil {
		return err
	}

	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return errCodeExchange
	}

	rawID, _ := token.Extra("id_token").(string)
	id, err := provider.Verifier(&oidc.Config{ClientID: settings.ClientID}).Verify(ctx, rawID)
	if err != nil || id.Nonce != nonce || token.AccessToken == "" {
		return errSignInResponse
	}

	client.token = token.AccessToken
	if err := client.json(ctx, http.MethodGet, "/v1/session", nil, nil); err != nil {
		return err
	}

	err = saveSession(
		session{Endpoint: endpoint, AccessToken: token.AccessToken, Expiry: token.Expiry},
	)
	if err != nil {
		return err
	}

	fmt.Println("Signed in")

	return nil
}

func authorizationCode(ctx context.Context, config oauth2.Config) (string, string, string, error) {
	var random [64]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", "", "", err
	}

	state := hex.EncodeToString(random[:32])
	nonce := hex.EncodeToString(random[32:])
	verifier := oauth2.GenerateVerifier()

	listener, err := net.Listen("tcp4", "127.0.0.1:43873")
	if err != nil {
		return "", "", "", fmt.Errorf("open the local sign-in callback: %w", err)
	}

	codes := make(chan string, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("state") != state {
			http.Error(w, "Invalid sign-in callback", http.StatusBadRequest)

			return
		}

		code := query.Get("code")
		if code == "" {
			http.Error(w, "Authentik did not authorize this sign-in", http.StatusForbidden)
		} else {
			fmt.Fprintln(w, "Return to the terminal to finish signing in.")
		}

		select {
		case codes <- code:
		default:
		}
	})

	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)

	address := config.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier), oidc.Nonce(nonce))
	fmt.Printf("Open this URL to sign in:\n%s\n", address)

	select {
	case code := <-codes:
		if code == "" {
			return "", "", "", errSignInDenied
		}

		return code, verifier, nonce, nil
	case <-ctx.Done():
		return "", "", "", ctx.Err()
	}
}

func sessionPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, "kosm", "session.json"), nil
}

func loadSession(endpoint string) (string, error) {
	path, err := sessionPath()
	if err != nil {
		return "", err
	}

	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", errSessionMissing
	}

	if err != nil {
		return "", err
	}

	var current session
	if err := json.Unmarshal(data, &current); err != nil {
		return "", err
	}

	if endpoint != current.Endpoint || current.AccessToken == "" ||
		!current.Expiry.IsZero() && time.Now().After(current.Expiry) {
		return "", errSessionExpired
	}

	return current.AccessToken, nil
}

func saveSession(current session) error {
	path, err := sessionPath()
	if err != nil {
		return err
	}

	dir := filepath.Dir(path)
	err = os.MkdirAll(dir, privateDirMode)
	if err != nil {
		return err
	}

	file, err := os.CreateTemp(dir, "session-")
	if err != nil {
		return err
	}

	defer os.Remove(file.Name())

	if err := json.NewEncoder(file).Encode(current); err != nil {
		file.Close()

		return err
	}

	if err := file.Close(); err != nil {
		return err
	}

	return os.Rename(file.Name(), path)
}
