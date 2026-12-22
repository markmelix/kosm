package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gofrs/flock"
	"golang.org/x/oauth2"
)

const privateDirMode = 0o700

var (
	errSessionMissing = errors.New("run kosm login first")
	errSessionExpired = errors.New("run kosm login to start a new session")
	errSessionRefresh = errors.New("could not refresh the sign-in session; retry shortly")
)

type session struct {
	Endpoint     string    `json:"endpoint"`
	AccessToken  string    `json:"accessToken"`
	Expiry       time.Time `json:"expiry"`
	RefreshToken string    `json:"refreshToken"`
	TokenURL     string    `json:"tokenUrl"`
	ClientID     string    `json:"clientId"`
}

func loadSession(ctx context.Context, endpoint string) (string, error) {
	path, err := sessionPath()
	if err != nil {
		return "", err
	}

	current, err := readSession(path, endpoint)
	if err != nil {
		return "", err
	}

	if current.valid() {
		return current.AccessToken, nil
	}

	if current.RefreshToken == "" {
		return "", errSessionExpired
	}

	return refreshSession(ctx, path, endpoint)
}

func refreshSession(ctx context.Context, path, endpoint string) (string, error) {
	const refreshTimeout = 15 * time.Second
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()

	lock, err := lockSession(ctx, path)
	if err != nil {
		return "", err
	}
	defer func() { _ = lock.Close() }()

	current, err := readSession(path, endpoint)
	if err != nil {
		return "", err
	}

	if current.valid() {
		return current.AccessToken, nil
	}

	current, err = current.refresh(ctx)
	if err != nil {
		return "", err
	}

	err = writeSession(path, current)
	if err != nil {
		return "", err
	}

	return current.AccessToken, nil
}

func (current session) valid() bool {
	const refreshMargin = 10 * time.Second

	return current.Expiry.IsZero() || time.Now().Add(refreshMargin).Before(current.Expiry)
}

func (current session) refresh(ctx context.Context) (session, error) {
	if current.RefreshToken == "" || current.ClientID == "" || !httpsURL(current.TokenURL) {
		return current, errSessionExpired
	}

	config := tokenConfig(current.ClientID, current.TokenURL)
	var previous oauth2.Token
	previous.RefreshToken = current.RefreshToken
	token, err := config.TokenSource(tokenRequestContext(ctx), &previous).Token()
	if err != nil {
		return current, refreshError(err)
	}

	current.AccessToken = token.AccessToken
	current.Expiry = token.Expiry
	current.RefreshToken = token.RefreshToken

	return current, nil
}

func refreshError(err error) error {
	var response *oauth2.RetrieveError
	if errors.As(err, &response) && response.ErrorCode == "invalid_grant" {
		return errSessionExpired
	}

	return errSessionRefresh
}

func tokenConfig(clientID, tokenURL string) oauth2.Config {
	var config oauth2.Config
	config.ClientID = clientID
	config.Endpoint.TokenURL = tokenURL
	config.Endpoint.AuthStyle = oauth2.AuthStyleInParams

	return config
}

func tokenRequestContext(ctx context.Context) context.Context {
	var client http.Client
	if configured, ok := ctx.Value(oauth2.HTTPClient).(*http.Client); ok && configured != nil {
		client = *configured
	}

	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return context.WithValue(ctx, oauth2.HTTPClient, &client)
}

func sessionPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate session directory: %w", err)
	}

	return filepath.Join(dir, "kosm", "session.json"), nil
}

func readSession(path, endpoint string) (session, error) {
	var current session
	data, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, os.ErrNotExist) {
		return current, errSessionMissing
	}

	if err != nil {
		return current, fmt.Errorf("read session: %w", err)
	}

	err = json.Unmarshal(data, &current)
	if err != nil || current.Endpoint != endpoint || current.AccessToken == "" {
		return session{}, errSessionExpired
	}

	return current, nil
}

func saveSession(ctx context.Context, current session) error {
	path, err := sessionPath()
	if err != nil {
		return err
	}

	err = os.MkdirAll(filepath.Dir(path), privateDirMode)
	if err != nil {
		return fmt.Errorf("create session directory: %w", err)
	}

	lock, err := lockSession(ctx, path)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()

	return writeSession(path, current)
}

func lockSession(ctx context.Context, path string) (*flock.Flock, error) {
	const retryDelay = 50 * time.Millisecond
	lock := flock.New(path + ".lock")
	locked, err := lock.TryLockContext(ctx, retryDelay)
	if err != nil {
		return nil, fmt.Errorf("lock session: %w", err)
	}

	if !locked {
		return nil, errSessionRefresh
	}

	return lock, nil
}

func writeSession(path string, current session) error {
	file, err := os.CreateTemp(filepath.Dir(path), "session-")
	if err != nil {
		return fmt.Errorf("create session file: %w", err)
	}
	defer func() { _ = os.Remove(file.Name()) }()

	encoder := json.NewEncoder(file)
	// #nosec G117 -- The session is persisted in an owner-only file.
	writeErr := encoder.Encode(current)
	closeErr := file.Close()
	err = errors.Join(writeErr, closeErr)
	if err != nil {
		return fmt.Errorf("write session: %w", err)
	}

	err = os.Rename(file.Name(), path)
	if err != nil {
		return fmt.Errorf("replace session: %w", err)
	}

	return nil
}
