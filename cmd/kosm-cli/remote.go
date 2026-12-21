package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/markmelix/kosm/internal/api"
	"github.com/markmelix/kosm/internal/buildcontext"
)

type remoteClient struct {
	endpoint string
	token    string
}

type remoteError struct {
	code    int
	message string
}

func (e *remoteError) Error() string {
	return fmt.Sprintf("Kosm API (%d): %s", e.code, e.message)
}

func (c remoteClient) json(ctx context.Context, method, path string, input, output any) error {
	var payload []byte
	if input != nil {
		var err error
		payload, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}

	body, err := c.request(ctx, method, path, "application/json", bytes.NewReader(payload))
	if err != nil {
		return err
	}

	defer body.Close()

	if output != nil {
		return json.NewDecoder(body).Decode(output)
	}

	return nil
}

func (c remoteClient) request(
	ctx context.Context,
	method, path, kind string,
	input io.Reader,
) (io.ReadCloser, error) {
	endpoint, err := url.Parse(c.endpoint)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" ||
		endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" || endpoint.Path != "" {
		return nil, errors.New("KOSM_API_URL must be an HTTPS origin")
	}

	request, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, input)
	if err != nil {
		return nil, err
	}

	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}

	request.Header.Set("Content-Type", kind)

	client := http.Client{
		Transport:     nil,
		Jar:           nil,
		Timeout:       0,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}

	if response.StatusCode >= 300 {
		defer response.Body.Close()
		message, _ := io.ReadAll(io.LimitReader(response.Body, 4096))

		return nil, &remoteError{
			code:    response.StatusCode,
			message: string(bytes.TrimSpace(message)),
		}
	}

	return response.Body, nil
}

func (c cli) remotePath() string {
	return "/v1/services/" + c.manifest.Service.Name
}

func (c cli) remoteBuild(ctx context.Context) (api.Service, error) {
	if err := checkDockerfile(); err != nil {
		return api.Service{}, err
	}

	contextFile, err := os.CreateTemp("", "kosm-context-*.tar")
	if err != nil {
		return api.Service{}, err
	}

	defer os.Remove(contextFile.Name())
	defer contextFile.Close()

	if err := buildcontext.Write(contextFile, "."); err != nil {
		return api.Service{}, err
	}

	if _, err := contextFile.Seek(0, io.SeekStart); err != nil {
		return api.Service{}, err
	}

	fmt.Printf("Building %s remotely\n", c.manifest.Service.Name)
	query := url.Values{"port": {strconv.Itoa(c.manifest.Service.Port)}}
	if pg := c.manifest.Postgres; pg.Enabled {
		query.Set("postgres", pg.Cluster)
		query.Set("retention", pg.Retention)
	}

	path := c.remotePath() + "/build?" + query.Encode()
	body, err := c.remote.request(ctx, http.MethodPost, path, "application/x-tar", contextFile)
	if err != nil {
		return api.Service{}, err
	}

	defer body.Close()

	var service api.Service
	err = json.NewDecoder(body).Decode(&service)

	return service, err
}

func (c cli) remoteDestroy(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	if err := c.remote.json(ctx, http.MethodDelete, c.remotePath(), nil, nil); err != nil {
		return err
	}

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}

		_, err := c.get(ctx)
		if err != nil {
			var response *remoteError
			if errors.As(err, &response) && response.code == http.StatusNotFound {
				return nil
			}

			return err
		}
	}
}
