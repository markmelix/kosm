package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/markmelix/kosm/internal/api"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

const rolloutInterval = 2 * time.Second

var (
	errRolloutTarget = errors.New(
		"provide the service UID and generation returned by deploy or rollback",
	)
	errReleaseChanged = errors.New("service changed while waiting for this rollout")
)

type rolloutInput struct {
	Name       string `json:"name"       jsonschema:"Kosm service name"`
	UID        string `json:"uid"        jsonschema:"Service UID returned by deploy or rollback"`
	Generation int64  `json:"generation" jsonschema:"Service generation returned by deploy or rollback"`
}

type rolloutResult struct {
	Phase   string      `json:"phase"`
	Service api.Service `json:"service"`
}

func (s *toolServer) waitForRollout(
	ctx context.Context, info *auth.TokenInfo, input rolloutInput,
) (rolloutResult, error) {
	if !api.ValidName(input.Name) {
		return rolloutResult{}, errServiceName
	}

	if input.UID == "" || input.Generation < 1 {
		return rolloutResult{}, errRolloutTarget
	}

	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()

	token, err := s.platform.credentials(ctx, info)
	if err != nil {
		return rolloutResult{}, err
	}

	const maxPolls = 5
	var result rolloutResult
	for attempt := range maxPolls {
		result, err = s.platform.rolloutStatus(ctx, token, input)
		if err != nil || result.Phase == "Ready" || result.Phase == "Failed" ||
			attempt == maxPolls-1 {
			return result, err
		}

		err = sleepUntilPoll(ctx)
		if err != nil {
			return result, err
		}
	}

	return result, nil
}

func (p platformClient) rolloutStatus(
	ctx context.Context,
	token string,
	input rolloutInput,
) (rolloutResult, error) {
	request, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()

	body, err := p.call(request, token, http.MethodGet, api.ServicesPath+"/"+input.Name, nil)
	if err != nil {
		return rolloutResult{}, err
	}

	defer func() { _ = body.Close() }()

	response, err := readResponse(body)
	if err != nil {
		return rolloutResult{}, err
	}

	var service api.Service
	err = json.Unmarshal(response, &service)
	if err != nil {
		return rolloutResult{}, fmt.Errorf("decode Kosm rollout: %w", err)
	}

	if service.Metadata.UID != input.UID || service.Metadata.Generation != input.Generation {
		return rolloutResult{}, errReleaseChanged
	}

	return rolloutResult{Phase: service.Phase(), Service: service}, nil
}

func sleepUntilPoll(ctx context.Context) error {
	timer := time.NewTimer(rolloutInterval)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return fmt.Errorf("wait for rollout: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}
