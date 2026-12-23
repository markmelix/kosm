package main

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/buildcontext"
)

const (
	githubAPIHost     = "api.github.com"
	maxGitHubMetadata = 16 << 10
)

var (
	errGitHubConfig     = errors.New("invalid GitHub App configuration")
	errRepositoryAccess = errors.New(
		"repository is not accessible; connect it to the Kosm GitHub App and ask the Kosm operator to grant access",
	)
	errCommitNotPushed = errors.New("commit is not reachable from the remote branch")
	errGitHubRequest   = errors.New("GitHub request failed")
	errGitHubRateLimit = errors.New(
		"GitHub rate limit reached; retry after the GitHub rate limit resets",
	)
)

type githubSource struct {
	appSlug      string
	appID        string
	signer       jose.Signer
	repositories map[string]githubRepository
}

type githubRepository struct {
	Installation int64    `json:"installationId"`
	Subjects     []string `json:"subjects"`
}

func configureGitHub() (githubSource, error) {
	var source githubSource
	source.appSlug = os.Getenv("KOSM_GITHUB_APP_SLUG")
	config := os.Getenv("KOSM_GITHUB_REPOSITORIES")
	source.appID = os.Getenv("KOSM_GITHUB_APP_ID")
	keyPath := os.Getenv("KOSM_GITHUB_APP_KEY_FILE")
	if source.appID == "" && config == "" {
		return source, nil
	}

	appID, err := strconv.ParseInt(source.appID, 10, 64)
	if err != nil || appID <= 0 || keyPath == "" {
		return source, errGitHubConfig
	}

	err = json.Unmarshal([]byte(config), &source.repositories)
	if err != nil {
		return source, fmt.Errorf("decode GitHub repository access: %w", err)
	}

	for repository, access := range source.repositories {
		if !api.ValidRepository(repository) || repository != strings.ToLower(repository) ||
			access.Installation <= 0 || len(access.Subjects) == 0 {
			return source, errGitHubConfig
		}
	}

	err = source.configureSigner(keyPath)

	return source, err
}

func (g *githubSource) configureSigner(keyPath string) error {
	data, err := os.ReadFile(filepath.Clean(keyPath))
	if err != nil {
		return fmt.Errorf("read GitHub App key: %w", err)
	}

	block, _ := pem.Decode(data)
	if block == nil {
		return errGitHubConfig
	}

	var key *rsa.PrivateKey
	if block.Type == "RSA PRIVATE KEY" {
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	} else {
		var parsed any
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		key, _ = parsed.(*rsa.PrivateKey)
	}

	if err != nil || key == nil {
		return errGitHubConfig
	}

	g.signer, err = jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, nil)
	if err != nil {
		return fmt.Errorf("configure GitHub App signer: %w", err)
	}

	return nil
}

func (g *githubSource) checkout(
	ctx context.Context,
	source api.GitRequest,
	actor, destination string,
) error {
	token, err := g.repositoryToken(ctx, source.Repository, actor)
	if err != nil {
		return err
	}

	path := "/repos/" + source.Repository
	err = verifyRemoteCommit(ctx, path, source, token)
	if err != nil {
		return err
	}

	response, err := githubRequest(ctx, http.MethodGet, path+"/tarball/"+source.Commit, token, nil)
	if err != nil {
		return err
	}

	defer func() { _ = response.Body.Close() }()

	err = buildcontext.ExtractRepository(destination, response.Body)
	if err != nil {
		return fmt.Errorf("extract GitHub archive: %w", err)
	}

	return nil
}

func verifyRemoteCommit(
	ctx context.Context,
	path string,
	source api.GitRequest,
	token string,
) error {
	head, err := remoteBranchHead(ctx, path, source.Branch, token)
	if err != nil {
		return err
	}

	if head == source.Commit {
		return nil
	}

	comparison := source.Commit + "..." + head
	response, err := githubRequest(
		ctx,
		http.MethodGet,
		path+"/compare/"+comparison+"?per_page=1",
		token,
		nil,
	)
	if errors.Is(err, errRepositoryAccess) {
		return errCommitNotPushed
	}

	if err != nil {
		return err
	}

	defer func() { _ = response.Body.Close() }()

	var result struct {
		Status string `json:"status"`
	}
	err = json.NewDecoder(io.LimitReader(response.Body, buildcontext.Limit)).Decode(&result)
	if err != nil {
		return fmt.Errorf("decode GitHub comparison: %w", err)
	}

	if result.Status != "ahead" && result.Status != "identical" {
		return errCommitNotPushed
	}

	return nil
}

func remoteBranchHead(ctx context.Context, path, branch, token string) (string, error) {
	response, err := githubRequest(
		ctx,
		http.MethodGet,
		path+"/git/ref/heads/"+branch,
		token,
		nil,
	)
	if err != nil {
		return "", err
	}

	defer func() { _ = response.Body.Close() }()

	var ref struct {
		Object struct {
			SHA string `json:"sha"`
		} `json:"object"`
	}
	err = json.NewDecoder(io.LimitReader(response.Body, maxGitHubMetadata)).Decode(&ref)
	if err != nil || !api.ValidCommit(ref.Object.SHA) {
		return "", errGitHubRequest
	}

	return ref.Object.SHA, nil
}

func (g *githubSource) repositoryAccessMessage() string {
	if g.appSlug == "" {
		return errRepositoryAccess.Error()
	}

	var install url.URL
	install.Scheme, install.Host = "https", "github.com"
	install.Path = "/apps/" + g.appSlug + "/installations/new"

	return errRepositoryAccess.Error() + ". Install: " + install.String()
}

func (g *githubSource) canDeploy(repository, actor string, requiresPrivate bool) bool {
	access, private := g.repositories[repository]
	if !private {
		return !requiresPrivate
	}

	return slices.Contains(access.Subjects, actor)
}

func (g *githubSource) repositoryToken(
	ctx context.Context,
	repository, actor string,
) (string, error) {
	access, private := g.repositories[repository]
	if !private {
		return "", nil
	}

	if !g.canDeploy(repository, actor, true) {
		return "", errRepositoryAccess
	}

	now := time.Now()
	const clockSkew = time.Minute
	const assertionLifetime = 5 * time.Minute
	assertion, err := jwt.Signed(g.signer).Claims(jwt.Claims{
		Issuer:    g.appID,
		IssuedAt:  jwt.NewNumericDate(now.Add(-clockSkew)),
		Expiry:    jwt.NewNumericDate(now.Add(assertionLifetime)),
		Subject:   "",
		Audience:  nil,
		NotBefore: nil,
		ID:        "",
	}).Serialize()
	if err != nil {
		return "", fmt.Errorf("create GitHub App assertion: %w", err)
	}

	return installationToken(ctx, repository, access.Installation, assertion)
}

func installationToken(
	ctx context.Context,
	repository string,
	installation int64,
	assertion string,
) (string, error) {
	_, name, _ := strings.Cut(repository, "/")
	input := struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}{Repositories: []string{name}, Permissions: map[string]string{"contents": "read"}}
	body, err := json.Marshal(input)
	if err != nil {
		return "", fmt.Errorf("encode GitHub token request: %w", err)
	}

	path := "/app/installations/" + strconv.FormatInt(installation, 10) + "/access_tokens"
	response, err := githubRequest(ctx, http.MethodPost, path, assertion, bytes.NewReader(body))
	if err != nil {
		return "", err
	}

	defer func() { _ = response.Body.Close() }()

	var credential struct {
		Token string `json:"token"`
	}
	err = json.NewDecoder(io.LimitReader(response.Body, maxGitHubMetadata)).Decode(&credential)
	if err != nil || credential.Token == "" {
		return "", errGitHubRequest
	}

	return credential.Token, nil
}

func githubRequest(
	ctx context.Context,
	method, path, token string,
	body io.Reader,
) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, "https://"+githubAPIHost+path, body)
	if err != nil {
		return nil, errGitHubRequest
	}

	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-Github-Api-Version", "2022-11-28")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}

	client := http.Client{Transport: nil, Jar: nil, Timeout: 0, CheckRedirect: githubRedirect}
	response, err := client.Do(request)
	if err != nil {
		return nil, errGitHubRequest
	}

	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, nil
	}

	_ = response.Body.Close()

	if response.StatusCode == http.StatusTooManyRequests ||
		(response.StatusCode == http.StatusForbidden &&
			(response.Header.Get("X-Ratelimit-Remaining") == "0" || response.Header.Get("Retry-After") != "")) {
		return nil, errGitHubRateLimit
	}

	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusForbidden {
		return nil, errRepositoryAccess
	}

	return nil, fmt.Errorf("%w: HTTP %d", errGitHubRequest, response.StatusCode)
}

func githubRedirect(request *http.Request, previous []*http.Request) error {
	if len(previous) != 1 || request.URL.Scheme != "https" ||
		request.URL.Host != "codeload.github.com" {
		return http.ErrUseLastResponse
	}

	request.Header.Del("Authorization")
	request.Header.Del("Referer")

	return nil
}
