package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

const testAPIEndpoint = "https://kosm.example"

var errUnexpectedAccessToken = errors.New("unexpected access token")

func TestRefreshPersistsRotatedToken(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	provider := httptest.NewTLSServer(
		http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.FormValue("grant_type") != "refresh_token" ||
				r.FormValue("refresh_token") != "first" ||
				r.FormValue("client_id") != "kosm-cli" {
				http.Error(response, "unexpected refresh request", http.StatusBadRequest)

				return
			}

			response.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(
				response,
				`{"access_token":"updated","refresh_token":"rotated","expires_in":1800}`,
			)
		}),
	)
	defer provider.Close()

	path := filepath.Join(t.TempDir(), "session.json")
	writeExpiredSession(t, path, provider.URL)
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, provider.Client())
	results := make(chan error, 2)

	for range cap(results) {
		go func() {
			token, err := refreshSession(ctx, path, testAPIEndpoint)
			if err == nil && token != "updated" {
				err = errUnexpectedAccessToken
			}

			results <- err
		}()
	}

	for range cap(results) {
		err := <-results
		if err != nil {
			t.Fatal(err)
		}
	}

	current, err := readSession(path, testAPIEndpoint)
	if err != nil || current.RefreshToken != "rotated" || !current.valid() || calls.Load() != 1 {
		t.Fatalf("refresh state was not reused, calls=%d, error=%v", calls.Load(), err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}

	checkSessionFileMode(t, info.Mode())
}

func TestRevokedRefreshRequiresLogin(t *testing.T) {
	t.Parallel()

	provider := httptest.NewTLSServer(
		http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"error":"invalid_grant"}`)
		}),
	)
	defer provider.Close()

	path := filepath.Join(t.TempDir(), "session.json")
	writeExpiredSession(t, path, provider.URL)
	ctx := context.WithValue(t.Context(), oauth2.HTTPClient, provider.Client())
	_, err := refreshSession(ctx, path, testAPIEndpoint)
	if !errors.Is(err, errSessionExpired) {
		t.Fatalf("expected a fresh sign-in to be required, got %v", err)
	}
}

func writeExpiredSession(t *testing.T, path, tokenURL string) {
	t.Helper()

	current := session{
		Endpoint:     testAPIEndpoint,
		AccessToken:  "previous",
		Expiry:       time.Now().Add(-time.Minute),
		RefreshToken: "first",
		TokenURL:     tokenURL,
		ClientID:     "kosm-cli",
	}

	err := writeSession(path, current)
	if err != nil {
		t.Fatal(err)
	}
}

func checkSessionFileMode(t *testing.T, mode os.FileMode) {
	t.Helper()

	if runtime.GOOS != "windows" && mode.Perm() != 0o600 {
		t.Fatalf("unexpected session file permissions: %o", mode.Perm())
	}
}
