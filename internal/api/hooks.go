package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/hooks"
	"github.com/haiquand/drey/internal/store"
)

type hookIDInput struct {
	ID string `path:"id" doc:"Hook id"`
}
type hookOutput struct{ Body hookResponse }
type hookListOutput struct{ Body hookListResponse }
type createHookInput struct{ Body createHookRequest }
type updateHookInput struct {
	ID   string `path:"id" doc:"Hook id"`
	Body updateHookRequest
}
type testHookOutput struct{ Body hookTestResponse }

// transientHookTestRequest carries an unsaved hook form config for POST
// /api/v1/hooks/test. Secret holds the transient hook secret; it is never
// persisted, logged, or echoed back.
type transientHookTestRequest struct {
	URL          string            `json:"url" doc:"Hook endpoint URL"`
	Method       string            `json:"method,omitempty" doc:"HTTP method (GET, POST or PUT)"`
	Headers      map[string]string `json:"headers,omitempty" doc:"Static request headers"`
	BodyTemplate string            `json:"body_template,omitempty" doc:"Body template with {{status}} placeholders"`
	Secret       string            `json:"secret,omitempty" doc:"Transient hook secret (never persisted or returned)"`
	SecretHeader string            `json:"secret_header,omitempty" doc:"Header that receives the hook secret"`
	SecretPrefix string            `json:"secret_prefix,omitempty" doc:"Prefix prepended to the hook secret"`
}

type testHookConfigInput struct{ Body transientHookTestRequest }

// HookConfigTester is the optional capability used by POST /api/v1/hooks/test.
// *hooks.Dispatcher implements it without touching the hook store.
type HookConfigTester interface {
	TestConfig(ctx context.Context, cfg hooks.Config, secret []byte) (hooks.Result, error)
}

var _ HookConfigTester = (*hooks.Dispatcher)(nil)

func registerHookOperations(api huma.API, s *Server) {
	huma.Register(api, huma.Operation{
		OperationID: "listHooks", Method: http.MethodGet,
		Path: apiPrefix + "/hooks", Summary: "List hooks", Tags: []string{"hooks"},
	}, s.listHooks)
	huma.Register(api, huma.Operation{
		OperationID: "getHook", Method: http.MethodGet,
		Path: apiPrefix + "/hooks/{id}", Summary: "Get one hook", Tags: []string{"hooks"},
	}, s.getHook)
	huma.Register(api, huma.Operation{
		OperationID: "createHook", Method: http.MethodPost,
		Path: apiPrefix + "/hooks", Summary: "Create a hook", Tags: []string{"hooks"},
		DefaultStatus: http.StatusCreated, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.createHook)
	huma.Register(api, huma.Operation{
		OperationID: "updateHook", Method: http.MethodPut,
		Path: apiPrefix + "/hooks/{id}", Summary: "Update a hook", Tags: []string{"hooks"},
		MaxBodyBytes: MaxRequestBodyBytes,
	}, s.updateHook)
	huma.Register(api, huma.Operation{
		OperationID: "deleteHook", Method: http.MethodDelete,
		Path: apiPrefix + "/hooks/{id}", Summary: "Delete a hook", Tags: []string{"hooks"},
		DefaultStatus: http.StatusNoContent,
	}, s.deleteHook)
	huma.Register(api, huma.Operation{
		OperationID: "testHook", Method: http.MethodPost,
		Path: apiPrefix + "/hooks/{id}/test", Summary: "Test a hook without exposing its secret", Tags: []string{"hooks"},
		DefaultStatus: http.StatusOK,
	}, s.testHook)
	huma.Register(api, huma.Operation{
		OperationID: "testHookConfig", Method: http.MethodPost,
		Path: apiPrefix + "/hooks/test", Summary: "Test a transient hook config without persisting it", Tags: []string{"hooks"},
		DefaultStatus: http.StatusOK, MaxBodyBytes: MaxRequestBodyBytes,
	}, s.testHookConfig)
}

func (s *Server) listHooks(ctx context.Context, _ *struct{}) (*hookListOutput, error) {
	hooksList, err := s.store.ListHooks(ctx)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]hookResponse, 0, len(hooksList))
	for i := range hooksList {
		out = append(out, toHookResponse(&hooksList[i]))
	}
	return &hookListOutput{Body: hookListResponse{Hooks: out}}, nil
}

func (s *Server) getHook(ctx context.Context, in *hookIDInput) (*hookOutput, error) {
	hook, err := s.store.GetHook(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	return &hookOutput{Body: toHookResponse(hook)}, nil
}

func (s *Server) createHook(ctx context.Context, in *createHookInput) (*hookOutput, error) {
	managedBy, err := validateUICreateManagedBy(in.Body.ManagedBy)
	if err != nil {
		return nil, err
	}
	name, err := requiredText("name", in.Body.Name)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	hookType := store.HookType(strings.TrimSpace(in.Body.Type))
	if hookType == "" {
		hookType = store.HookTypeHTTP
	}
	if hookType != store.HookTypeHTTP {
		return nil, huma.Error400BadRequest(`type must be "http"`)
	}
	if _, err := hooks.ParseConfig(in.Body.Config); err != nil {
		if statusErr := hookValidationError(err); statusErr != nil {
			return nil, statusErr
		}
		return nil, huma.Error400BadRequest("invalid hook config: " + err.Error())
	}
	enabled := true
	if in.Body.Enabled != nil {
		enabled = *in.Body.Enabled
	}
	var secret []byte
	if in.Body.Secret != nil {
		secret = []byte(*in.Body.Secret)
	}
	hook, err := s.store.CreateHook(ctx, store.CreateHookParams{
		Name: name, Type: hookType, Config: in.Body.Config, Secret: secret, Enabled: enabled,
		ManagedBy: managedBy,
	})
	if err != nil {
		return nil, apiError(err)
	}
	return &hookOutput{Body: toHookResponse(hook)}, nil
}

func (s *Server) updateHook(ctx context.Context, in *updateHookInput) (*hookOutput, error) {
	current, err := s.store.GetHook(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("hook", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	params := store.UpdateHookParams{
		Name: trimmedPointer(in.Body.Name), Enabled: in.Body.Enabled,
	}
	if in.Body.ManagedBy != nil {
		managedBy, err := validateUIUpdateManagedBy(*in.Body.ManagedBy)
		if err != nil {
			return nil, err
		}
		params.ManagedBy = &managedBy
	}
	if in.Body.Type != nil {
		hookType := store.HookType(strings.TrimSpace(*in.Body.Type))
		if hookType != store.HookTypeHTTP {
			return nil, huma.Error400BadRequest(`type must be "http"`)
		}
		params.Type = &hookType
	}
	if in.Body.Config != nil {
		if _, err := hooks.ParseConfig(*in.Body.Config); err != nil {
			if statusErr := hookValidationError(err); statusErr != nil {
				return nil, statusErr
			}
			return nil, huma.Error400BadRequest("invalid hook config: " + err.Error())
		}
		params.Config = in.Body.Config
	}
	if in.Body.Secret != nil {
		params.Secret = []byte(*in.Body.Secret)
	}
	updated, err := s.store.UpdateHook(ctx, in.ID, params)
	if err != nil {
		return nil, apiError(err)
	}
	return &hookOutput{Body: toHookResponse(updated)}, nil
}

func (s *Server) deleteHook(ctx context.Context, in *hookIDInput) (*deleteOutput, error) {
	current, err := s.store.GetHook(ctx, in.ID)
	if err != nil {
		return nil, apiError(err)
	}
	if err := rejectGitManaged("hook", current.Name, current.ManagedBy); err != nil {
		return nil, err
	}
	if err := s.store.DeleteHook(ctx, in.ID); err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.logger.Error("delete hook failed", "hook_id", in.ID, "error", err)
		}
		return nil, apiError(err)
	}
	return &deleteOutput{}, nil
}

func (s *Server) testHook(ctx context.Context, in *hookIDInput) (*testHookOutput, error) {
	if s.hooks == nil {
		return nil, huma.Error501NotImplemented("hook test is not configured")
	}
	if _, err := s.store.GetHook(ctx, in.ID); err != nil {
		return nil, apiError(err)
	}
	result, err := s.hooks.TestHook(ctx, in.ID)
	if err != nil {
		return nil, hookTestHTTPError(err)
	}
	return &testHookOutput{Body: hookTestResponse{
		StatusCode: result.StatusCode, DurationMS: result.Duration.Milliseconds(),
	}}, nil
}

func (s *Server) testHookConfig(ctx context.Context, in *testHookConfigInput) (*testHookOutput, error) {
	if s.hooks == nil {
		return nil, huma.Error501NotImplemented("hook test is not configured")
	}
	tester, ok := s.hooks.(HookConfigTester)
	if !ok {
		return nil, huma.Error501NotImplemented("hook test is not configured")
	}
	req := in.Body
	cfg := hooks.Config{
		Method:       req.Method,
		URL:          req.URL,
		Headers:      req.Headers,
		BodyTemplate: req.BodyTemplate,
		SecretHeader: req.SecretHeader,
		SecretPrefix: req.SecretPrefix,
	}
	var secret []byte
	if req.Secret != "" {
		secret = []byte(req.Secret)
	}
	result, err := tester.TestConfig(ctx, cfg, secret)
	if err != nil {
		redactions := make([][]byte, 0, 1+len(req.Headers))
		if req.Secret != "" {
			redactions = append(redactions, []byte(req.Secret))
		}
		for _, value := range req.Headers {
			if value != "" {
				redactions = append(redactions, []byte(value))
			}
		}
		return nil, hookTestHTTPErrorRedacted(err, redactions)
	}
	return &testHookOutput{Body: hookTestResponse{
		StatusCode: result.StatusCode, DurationMS: result.Duration.Milliseconds(),
	}}, nil
}

func hookTestHTTPError(err error) error {
	return hookTestHTTPErrorRedacted(err, nil)
}

func hookTestHTTPErrorRedacted(err error, redactions [][]byte) error {
	switch {
	case errors.Is(err, hooks.ErrHookNotFound):
		return huma.Error404NotFound("hook not found")
	case errors.Is(err, hooks.ErrInvalidConfig), errors.Is(err, hooks.ErrUnsupportedMethod),
		errors.Is(err, hooks.ErrUnsupportedScheme), errors.Is(err, hooks.ErrMissingHost),
		errors.Is(err, hooks.ErrURLCredentials), errors.Is(err, hooks.ErrInvalidHeader):
		message := strings.TrimSpace(sanitizeSecret(err.Error(), redactions...))
		if message == "" {
			message = "invalid hook config"
		}
		return huma.Error400BadRequest(message)
	case errors.Is(err, hooks.ErrTimeout):
		return huma.Error504GatewayTimeout("hook request timed out")
	case errors.Is(err, hooks.ErrUnexpectedStatus):
		return huma.Error502BadGateway("hook returned a non-2xx status")
	case errors.Is(err, hooks.ErrTransport), errors.Is(err, hooks.ErrCanceled):
		return huma.Error502BadGateway("hook request failed")
	default:
		return huma.Error500InternalServerError("hook test failed")
	}
}
