package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/markmelix/kosm/internal/api"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

var (
	errConfirmDestroy = errors.New("confirmation must match the service name")
	errTailLines      = errors.New("tailLines must be between 1 and 1000")
	errReleaseTarget  = errors.New("select a positive release ID or a full commit SHA")
)

type toolAccess int

const (
	readOnlyTool toolAccess = iota
	writeTool
	destructiveTool
)

type toolServer struct {
	platform   platformClient
	operations operationStore
}

type serviceInput struct {
	Name string `json:"name" jsonschema:"Kosm service name"`
}

type logsInput struct {
	Name      string `json:"name"                jsonschema:"Kosm service name"`
	TailLines int    `json:"tailLines,omitempty" jsonschema:"Number of recent lines from 1 to 1000, default 100"`
}

type gitInput struct {
	Name       string `json:"name"                jsonschema:"Service name in the committed kosm.toml"`
	Repository string `json:"repository"          jsonschema:"GitHub owner/repository"`
	Branch     string `json:"branch"              jsonschema:"Remote branch containing this commit"`
	Commit     string `json:"commit"              jsonschema:"Full 40-character commit SHA"`
	Directory  string `json:"directory,omitempty" jsonschema:"Project directory within the repository"`
}

type domainInput struct {
	Name   string `json:"name"   jsonschema:"Kosm service name"`
	Domain string `json:"domain" jsonschema:"Domain to verify and delegate"`
}

type rollbackInput struct {
	Name      string `json:"name"                jsonschema:"Kosm service name"`
	Commit    string `json:"commit,omitempty"    jsonschema:"Full commit SHA of a successful release"`
	ReleaseID int64  `json:"releaseId,omitempty" jsonschema:"ID of a successful release from history"`
}

type destroyInput struct {
	Name         string `json:"name"         jsonschema:"Kosm service name"`
	Confirmation string `json:"confirmation" jsonschema:"Repeat the service name after obtaining user confirmation"`
}

type operationInput struct {
	ID string `json:"id" jsonschema:"Operation ID returned by deploy or build"`
}

type servicesResult struct {
	Services []api.ServiceSummary `json:"services"`
}

type historyResult struct {
	Releases []api.ReleaseRecord `json:"releases"`
}

type destroyResult struct {
	Accepted bool `json:"accepted"`
}

type logsResult struct {
	Logs      string `json:"logs"`
	Truncated bool   `json:"truncated"`
}

func newToolServer(platform platformClient) *mcp.Server {
	var service toolServer
	service.platform = platform
	service.operations.entries = make(map[string]operationEntry)
	var implementation mcp.Implementation
	implementation.Name, implementation.Version = "kosm-mcp", "0.1.0"
	server := mcp.NewServer(&implementation, nil)

	registerReadTools(server, &service)
	registerWriteTools(server, &service)

	return server
}

func registerReadTools(server *mcp.Server, service *toolServer) {
	registerTool(server, "list_services",
		"List Kosm services and their rollout status.", readOnlyTool, service.listServices)
	registerTool(
		server,
		"get_service",
		"Get a service's source, endpoint and rollout generation.",
		readOnlyTool,
		service.getService,
	)
	registerTool(server, "get_logs",
		"Read a bounded snapshot of recent application logs.", readOnlyTool, service.getLogs)
	registerTool(server, "get_release_history",
		"List recorded rollouts and release IDs for a service.", readOnlyTool, service.history)
	registerTool(server, "wait_for_rollout",
		"Wait briefly for the given rollout generation.", readOnlyTool, service.waitForRollout)
	registerTool(
		server,
		"get_operation",
		"Check a build or deployment operation started by this user.",
		readOnlyTool,
		service.getOperation,
	)
}

func registerWriteTools(server *mcp.Server, service *toolServer) {
	registerTool(
		server,
		"build",
		"Build a committed, pushed GitHub revision and return an operation ID.",
		writeTool,
		service.build,
	)
	registerTool(
		server,
		"deploy",
		"Deploy a pushed GitHub commit. Check the returned operation ID with get_operation.",
		destructiveTool,
		service.deploy,
	)
	registerTool(
		server,
		"prepare_domain",
		"Get the next TXT or nameserver instructions for a custom domain.",
		writeTool,
		service.prepareDomain,
	)
	registerTool(
		server,
		"rollback",
		"Roll back to an earlier successful release by release ID or commit SHA.",
		destructiveTool,
		service.rollback,
	)
	registerTool(server, "destroy_service",
		"Delete a Kosm service after explicit user confirmation.", destructiveTool, service.destroy)
}

func registerTool[Input, Output any](
	server *mcp.Server, name, description string, access toolAccess,
	invoke func(context.Context, *auth.TokenInfo, Input) (Output, error),
) {
	var tool mcp.Tool
	tool.Name, tool.Description = name, description
	var annotations mcp.ToolAnnotations
	annotations.ReadOnlyHint = access == readOnlyTool
	destructive := access == destructiveTool
	annotations.DestructiveHint = &destructive
	tool.Annotations = &annotations
	mcp.AddTool(
		server,
		&tool,
		func(ctx context.Context, request *mcp.CallToolRequest, input Input) (
			*mcp.CallToolResult, Output, error,
		) {
			var token *auth.TokenInfo
			if request.Extra != nil {
				token = request.Extra.TokenInfo
			}

			output, err := invoke(ctx, token, input)

			return nil, output, err
		},
	)
}

func (s *toolServer) listServices(
	ctx context.Context,
	info *auth.TokenInfo,
	_ struct{},
) (servicesResult, error) {
	data, err := s.platform.json(ctx, info, http.MethodGet, api.ServicesPath, nil)
	if err != nil {
		return servicesResult{}, err
	}

	var services []api.ServiceSummary
	err = decodeAPI(data, &services)

	return servicesResult{Services: services}, err
}

func (s *toolServer) getService(
	ctx context.Context,
	info *auth.TokenInfo,
	input serviceInput,
) (api.Service, error) {
	var service api.Service
	err := s.serviceRequest(ctx, info, input.Name, http.MethodGet, "", nil, &service)

	return service, err
}

func (s *toolServer) history(
	ctx context.Context,
	info *auth.TokenInfo,
	input serviceInput,
) (historyResult, error) {
	service, err := s.getService(ctx, info, input)
	if err != nil {
		return historyResult{}, err
	}

	history := service.Status.History
	if history == nil {
		history = []api.ReleaseRecord{}
	}

	return historyResult{Releases: history}, nil
}

func (s *toolServer) getLogs(
	ctx context.Context,
	info *auth.TokenInfo,
	input logsInput,
) (logsResult, error) {
	if !api.ValidName(input.Name) {
		return logsResult{}, errServiceName
	}

	const maxLines = 1000
	if input.TailLines < 0 || input.TailLines > maxLines {
		return logsResult{}, errTailLines
	}

	ctx, cancel := context.WithTimeout(ctx, httpTimeout)
	defer cancel()

	token, err := s.platform.credentials(ctx, info)
	if err != nil {
		return logsResult{}, err
	}

	query := url.Values{"follow": {"false"}}
	if input.TailLines > 0 {
		query.Set("tailLines", strconv.Itoa(input.TailLines))
	}

	return s.platform.logs(ctx, token, api.ServicesPath+"/"+input.Name+"/logs?"+query.Encode())
}

func (s *toolServer) build(
	ctx context.Context,
	info *auth.TokenInfo,
	input gitInput,
) (operation, error) {
	return s.startGitAction(ctx, info, input, "/v1/builds/"+input.Name)
}

func (s *toolServer) deploy(
	ctx context.Context,
	info *auth.TokenInfo,
	input gitInput,
) (operation, error) {
	return s.startGitAction(ctx, info, input, api.ServicesPath+"/"+input.Name+"/deploy")
}

func (s *toolServer) startGitAction(
	ctx context.Context, info *auth.TokenInfo, input gitInput, path string,
) (operation, error) {
	if !api.ValidName(input.Name) {
		return operation{}, errServiceName
	}

	if !api.ValidRepository(input.Repository) || !api.ValidCommit(input.Commit) ||
		!api.ValidBranch(input.Branch) {
		return operation{}, errInvalidGit
	}

	token, err := s.platform.credentials(ctx, info)
	if err != nil {
		return operation{}, err
	}

	source := api.GitRequest{
		GitSource: api.GitSource{
			Repository: input.Repository,
			Commit:     input.Commit,
			Directory:  input.Directory,
		},
		Branch: input.Branch,
	}

	return s.operations.start(ctx, info.UserID, func(ctx context.Context) (api.BuildEvent, error) {
		return s.platform.gitAction(ctx, token, path, source)
	})
}

func (s *toolServer) getOperation(
	_ context.Context, info *auth.TokenInfo, input operationInput,
) (operation, error) {
	if info == nil || info.UserID == "" {
		return operation{}, errNoSession
	}

	return s.operations.get(input.ID, info.UserID)
}

func (s *toolServer) prepareDomain(
	ctx context.Context, info *auth.TokenInfo, input domainInput,
) (api.DomainInstructions, error) {
	return serviceRequest[api.DomainInstructions](
		ctx,
		s.platform,
		info,
		input.Name,
		http.MethodPut,
		"/domain",
		api.DomainRequest{Domain: input.Domain},
	)
}

func (s *toolServer) rollback(
	ctx context.Context,
	info *auth.TokenInfo,
	input rollbackInput,
) (api.Service, error) {
	if input.ReleaseID < 0 || (input.ReleaseID != 0 && input.Commit != "") ||
		(input.Commit != "" && !api.ValidCommit(input.Commit)) {
		return api.Service{}, errReleaseTarget
	}

	payload := api.RollbackRequest{
		ReleaseID:       input.ReleaseID,
		Commit:          input.Commit,
		ResourceVersion: "",
	}

	return serviceRequest[api.Service](
		ctx,
		s.platform,
		info,
		input.Name,
		http.MethodPost,
		"/rollback",
		payload,
	)
}

func (s *toolServer) destroy(
	ctx context.Context,
	info *auth.TokenInfo,
	input destroyInput,
) (destroyResult, error) {
	if input.Confirmation != input.Name {
		return destroyResult{}, errConfirmDestroy
	}

	_, err := serviceRequest[struct{}](
		ctx,
		s.platform,
		info,
		input.Name,
		http.MethodDelete,
		"",
		nil,
	)

	return destroyResult{Accepted: err == nil}, err
}

func (s *toolServer) serviceRequest(
	ctx context.Context,
	info *auth.TokenInfo,
	name, method, suffix string,
	payload, output any,
) error {
	if !api.ValidName(name) {
		return errServiceName
	}

	data, err := s.platform.json(ctx, info, method, api.ServicesPath+"/"+name+suffix, payload)
	if err != nil || output == nil {
		return err
	}

	return decodeAPI(data, output)
}

func decodeAPI(data json.RawMessage, output any) error {
	err := json.Unmarshal(data, output)
	if err != nil {
		return fmt.Errorf("decode Kosm API response: %w", err)
	}

	return nil
}
