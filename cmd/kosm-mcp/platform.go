package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/markmelix/kosm/internal/api"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

const (
	responseLimit = 256 << 10
	errorLimit    = 4096
)

var (
	errPlatformResponse = errors.New("kosm api returned an error")
	errBuildFailed      = errors.New("kosm build failed")
	errServiceName      = errors.New("provide a valid Kosm service name")
	errNoSession        = errors.New("sign in to Kosm before calling tools")
	errInvalidGit       = errors.New(
		"provide a GitHub repository, remote branch, and full commit SHA",
	)
	errNoBuildResult   = errors.New("kosm closed the build stream before returning a result")
	errResponseLimit   = errors.New("kosm returned more data than this tool can display")
	errInvalidBuild    = errors.New("kosm returned an invalid build event")
	errInvalidResponse = errors.New("kosm returned an invalid JSON response")
)

type platformClient struct {
	endpoint string
	client   *http.Client
	broker   oauthBroker
}

func (p platformClient) credentials(ctx context.Context, info *auth.TokenInfo) (string, error) {
	if info == nil {
		return "", errNoSession
	}

	raw, ok := info.Extra[mcpCredential].(string)
	if !ok || raw == "" {
		return "", errNoSession
	}

	return p.broker.exchange(ctx, raw)
}

func (p platformClient) json(
	ctx context.Context, info *auth.TokenInfo, method, path string, input any,
) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()

	token, err := p.credentials(ctx, info)
	if err != nil {
		return nil, err
	}

	body, err := p.call(ctx, token, method, path, input)
	if err != nil {
		return nil, err
	}

	defer func() { _ = body.Close() }()

	response, err := readResponse(body)
	if err != nil {
		return nil, err
	}

	if len(response) == 0 {
		return json.RawMessage("{}"), nil
	}

	if !json.Valid(response) {
		return nil, errInvalidResponse
	}

	return response, nil
}

func (p platformClient) call(
	ctx context.Context, token, method, path string, input any,
) (io.ReadCloser, error) {
	var body io.Reader
	if input != nil {
		payload, err := json.Marshal(input)
		if err != nil {
			return nil, fmt.Errorf("encode Kosm request: %w", err)
		}

		body = bytes.NewReader(payload)
	}

	request, err := http.NewRequestWithContext(ctx, method, p.endpoint+path, body)
	if err != nil {
		return nil, fmt.Errorf("create Kosm request: %w", err)
	}

	request.Header.Set("Authorization", "Bearer "+token)
	if input != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	response, err := p.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("call Kosm API: %w", err)
	}

	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response.Body, nil
	}

	defer func() { _ = response.Body.Close() }()

	message, _ := io.ReadAll(io.LimitReader(response.Body, errorLimit))

	return nil, fmt.Errorf(
		"%w (HTTP %d): %s",
		errPlatformResponse,
		response.StatusCode,
		strings.TrimSpace(string(message)),
	)
}

func readResponse(body io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, responseLimit+1))
	if err != nil {
		return nil, fmt.Errorf("read Kosm response: %w", err)
	}

	if len(data) > responseLimit {
		return nil, errResponseLimit
	}

	return data, nil
}

func (p platformClient) gitAction(
	ctx context.Context, token, path string, source api.GitRequest,
) (api.BuildEvent, error) {
	body, err := p.call(ctx, token, http.MethodPost, path, source)
	if err != nil {
		return api.BuildEvent{}, err
	}

	defer func() { _ = body.Close() }()

	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, api.MaxBuildEventSize)
	for scanner.Scan() {
		var event api.BuildEvent
		err = json.Unmarshal(scanner.Bytes(), &event)
		if err != nil {
			return api.BuildEvent{}, fmt.Errorf("decode Kosm build event: %w", err)
		}

		switch event.Type {
		case api.BuildLog:
			continue
		case api.BuildRelease, api.BuildImage:
			return event, nil
		case api.BuildError:
			return api.BuildEvent{}, fmt.Errorf("%w: %s", errBuildFailed, event.Value)
		default:
			return api.BuildEvent{}, errInvalidBuild
		}
	}

	err = scanner.Err()
	if err != nil {
		return api.BuildEvent{}, fmt.Errorf("read Kosm build stream: %w", err)
	}

	return api.BuildEvent{}, errNoBuildResult
}

func (p platformClient) logs(ctx context.Context, token, path string) (logsResult, error) {
	body, err := p.call(ctx, token, http.MethodGet, path, nil)
	if err != nil {
		return logsResult{}, err
	}

	defer func() { _ = body.Close() }()

	data, err := io.ReadAll(io.LimitReader(body, responseLimit+1))
	if err != nil {
		return logsResult{}, fmt.Errorf("read Kosm logs: %w", err)
	}

	return logsResult{
		Logs:      string(data[:min(len(data), responseLimit)]),
		Truncated: len(data) > responseLimit,
	}, nil
}
