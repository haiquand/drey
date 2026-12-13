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
	})
	if err != nil {
		return nil, apiError(err)
	}
	return &hookOutput{Body: toHookResponse(hook)}, nil
}

func (s *Server) updateHook(ctx context.Context, in *updateHookInput) (*hookOutput, error) {
	if _, err := s.store.GetHook(ctx, in.ID); err != nil {
		return nil, apiError(err)
	}
	params := store.UpdateHookParams{
		Name: trimmedPointer(in.Body.Name), Enabled: in.Body.Enabled,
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
	if err := s.store.DeleteHook(ctx, in.ID); err != nil {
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
		switch {
		case errors.Is(err, hooks.ErrHookNotFound):
			return nil, huma.Error404NotFound("hook not found")
		case errors.Is(err, hooks.ErrInvalidConfig), errors.Is(err, hooks.ErrUnsupportedMethod),
			errors.Is(err, hooks.ErrUnsupportedScheme), errors.Is(err, hooks.ErrMissingHost),
			errors.Is(err, hooks.ErrURLCredentials), errors.Is(err, hooks.ErrInvalidHeader):
			return nil, huma.Error400BadRequest(err.Error())
		case errors.Is(err, hooks.ErrTimeout):
			return nil, huma.Error504GatewayTimeout("hook request timed out")
		case errors.Is(err, hooks.ErrUnexpectedStatus):
			return nil, huma.Error502BadGateway("hook returned a non-2xx status")
		case errors.Is(err, hooks.ErrTransport), errors.Is(err, hooks.ErrCanceled):
			return nil, huma.Error502BadGateway("hook request failed")
		default:
			return nil, huma.Error500InternalServerError("hook test failed")
		}
	}
	return &testHookOutput{Body: hookTestResponse{
		StatusCode: result.StatusCode, DurationMS: result.Duration.Milliseconds(),
	}}, nil
}
