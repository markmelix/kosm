// Package kube sends Kubernetes API requests using the in-cluster service account.
package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const account = "/var/run/secrets/kubernetes.io/serviceaccount/"

type Client struct {
	http    *http.Client
	baseURL string
}

type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string {
	return fmt.Sprintf("Kubernetes API (%d): %s", e.Code, e.Message)
}

func InCluster() (*Client, error) {
	ca, err := os.ReadFile(account + "ca.crt")
	if err != nil {
		return nil, err
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("invalid Kubernetes service account CA")
	}

	var transport http.Transport
	var tlsConfig tls.Config
	tlsConfig.RootCAs = roots
	tlsConfig.MinVersion = tls.VersionTLS12
	transport.TLSClientConfig = &tlsConfig

	return &Client{
		http: &http.Client{
			Jar:           nil,
			Timeout:       0,
			Transport:     &transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		baseURL: "https://kubernetes.default.svc",
	}, nil
}

func (c *Client) Do(method, path, contentType string, input, output any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	return c.DoContext(ctx, method, path, contentType, input, output)
}

func (c *Client) DoContext(
	ctx context.Context,
	method, path, contentType string,
	input, output any,
) error {
	var payload []byte
	if input != nil {
		var err error
		payload, err = json.Marshal(input)
		if err != nil {
			return err
		}
	}

	body, err := c.Request(ctx, method, path, contentType, bytes.NewReader(payload))
	if err != nil {
		return err
	}

	defer body.Close()

	if output != nil {
		return json.NewDecoder(body).Decode(output)
	}

	return nil
}

func (c *Client) Request(
	ctx context.Context,
	method, path, contentType string,
	input io.Reader,
) (io.ReadCloser, error) {
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, input)
	if err != nil {
		return nil, err
	}

	token, err := os.ReadFile(account + "token")
	if err != nil {
		return nil, err
	}

	request.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	request.Header.Set("Content-Type", contentType)

	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}

	if response.StatusCode >= 300 {
		defer response.Body.Close()
		body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))

		return nil, &Error{Code: response.StatusCode, Message: string(body)}
	}

	return response.Body, nil
}
