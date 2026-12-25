package api

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/haiquand/drey/internal/store"
)

const (
	maxAuditListLimit          = 500
	maxAuditResourceTypes      = 32
	maxAuditResourceTypeLength = 64
)

type auditResponse struct {
	ID           string         `json:"id"`
	Actor        string         `json:"actor"`
	Action       string         `json:"action"`
	ResourceType string         `json:"resource_type"`
	ResourceID   string         `json:"resource_id"`
	ResourceName string         `json:"resource_name"`
	Trigger      string         `json:"trigger"`
	Status       string         `json:"status"`
	Detail       map[string]any `json:"detail"`
	ErrorMsg     string         `json:"error_msg"`
	DurationMS   int64          `json:"duration_ms"`
	CreatedAt    time.Time      `json:"created_at"`
}

type auditListResponse struct {
	Audits []auditResponse `json:"audits"`
	Total  int             `json:"total"`
}

type auditListOutput struct{ Body auditListResponse }

type listAuditsInput struct {
	ResourceType  string `query:"resource_type" doc:"Filter by exact resource type (legacy single-type form)"`
	ResourceTypes string `query:"resource_types" doc:"Comma-separated resource types matched with OR semantics (combined with resource_type when both are set). Up to 32 entries, each at most 64 characters; exceeding either limit returns 400."`
	ResourceID    string `query:"resource_id" doc:"Filter by resource id"`
	Action        string `query:"action" doc:"Filter by action"`
	Query         string `query:"q" doc:"Case-insensitive keyword over action, resource type/name/id, actor, error message and detail"`
	Limit         string `query:"limit" doc:"Maximum number of audit records (1-500, default 100)"`
	Offset        string `query:"offset" doc:"Number of matching records to skip (>=0, default 0)"`
}

func parseAuditResourceTypes(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	types := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > maxAuditResourceTypeLength {
			return nil, fmt.Errorf("resource_types entries must be at most %d characters", maxAuditResourceTypeLength)
		}
		types = append(types, trimmed)
	}
	if len(types) > maxAuditResourceTypes {
		return nil, fmt.Errorf("resource_types accepts at most %d entries", maxAuditResourceTypes)
	}
	return types, nil
}

type syncAuditInput struct {
	ID    string `path:"id" doc:"Git sync id"`
	Limit string `query:"limit" doc:"Maximum number of audit records (1-500, default 100)"`
}

func toAuditResponse(entry *store.AuditLog) auditResponse {
	detail := entry.Detail
	if detail == nil {
		detail = map[string]any{}
	}
	return auditResponse{
		ID:           entry.ID,
		Actor:        entry.Actor,
		Action:       entry.Action,
		ResourceType: entry.ResourceType,
		ResourceID:   entry.ResourceID,
		ResourceName: entry.ResourceName,
		Trigger:      entry.Trigger,
		Status:       string(entry.Status),
		Detail:       detail,
		ErrorMsg:     entry.ErrorMsg,
		DurationMS:   entry.DurationMs,
		CreatedAt:    entry.CreatedAt,
	}
}

func parseAuditLimit(value string) (int, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return store.DefaultAuditListLimit, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("limit must be an integer")
	}
	if limit < 1 || limit > maxAuditListLimit {
		return 0, fmt.Errorf("limit must be between 1 and %d", maxAuditListLimit)
	}
	return limit, nil
}

func parseAuditOffset(value string) (int, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return 0, nil
	}
	offset, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("offset must be an integer")
	}
	if offset < 0 {
		return 0, fmt.Errorf("offset must be greater than or equal to 0")
	}
	return offset, nil
}

func (s *Server) registerAuditOperations(api huma.API) {
	huma.Register(api, huma.Operation{
		OperationID: "listAudits",
		Method:      http.MethodGet,
		Path:        apiPrefix + "/audits",
		Summary:     "Query the unified control-plane audit log",
		Tags:        []string{"audits"},
	}, s.listAudits)
}

func (s *Server) listAudits(ctx context.Context, in *listAuditsInput) (*auditListOutput, error) {
	limit, err := parseAuditLimit(in.Limit)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	offset, err := parseAuditOffset(in.Offset)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	resourceTypes, err := parseAuditResourceTypes(in.ResourceTypes)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	filter := store.AuditFilter{
		ResourceType:  in.ResourceType,
		ResourceTypes: resourceTypes,
		ResourceID:    in.ResourceID,
		Action:        in.Action,
		Query:         in.Query,
		Limit:         limit,
		Offset:        offset,
	}
	total, err := s.store.CountAudits(ctx, filter)
	if err != nil {
		return nil, apiError(err)
	}
	entries, err := s.store.ListAudits(ctx, filter)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]auditResponse, 0, len(entries))
	for i := range entries {
		out = append(out, toAuditResponse(&entries[i]))
	}
	return &auditListOutput{Body: auditListResponse{Audits: out, Total: total}}, nil
}

func (s *Server) listSyncAudits(ctx context.Context, in *syncAuditInput) (*auditListOutput, error) {
	if _, err := s.store.GetGitSyncByID(ctx, in.ID); err != nil {
		return nil, apiError(err)
	}
	limit, err := parseAuditLimit(in.Limit)
	if err != nil {
		return nil, huma.Error400BadRequest(err.Error())
	}
	filter := store.AuditFilter{
		ResourceType: "git_sync",
		ResourceID:   strings.TrimSpace(in.ID),
		Limit:        limit,
	}
	total, err := s.store.CountAudits(ctx, filter)
	if err != nil {
		return nil, apiError(err)
	}
	entries, err := s.store.ListAudits(ctx, filter)
	if err != nil {
		return nil, apiError(err)
	}
	out := make([]auditResponse, 0, len(entries))
	for i := range entries {
		out = append(out, toAuditResponse(&entries[i]))
	}
	return &auditListOutput{Body: auditListResponse{Audits: out, Total: total}}, nil
}

// recordAudit writes one control-plane audit entry. Callers must only pass
// secret-free detail maps; failures are logged and never surface secrets.
func (s *Server) recordAudit(ctx context.Context, params store.RecordAuditParams) {
	if strings.TrimSpace(params.Actor) == "" {
		params.Actor = "admin"
	}
	if strings.TrimSpace(params.Trigger) == "" {
		params.Trigger = store.AuditTriggerManual
	}
	if params.Status == "" {
		params.Status = store.AuditStatusSucceeded
	}
	if _, err := s.store.RecordAudit(ctx, params); err != nil {
		s.logger.Error("audit record failed",
			"action", params.Action,
			"resource_type", params.ResourceType,
			"resource_id", params.ResourceID,
			"error", err)
		return
	}
	s.logger.Info("audit event",
		"action", params.Action,
		"resource_type", params.ResourceType,
		"resource_id", params.ResourceID,
		"resource_name", params.ResourceName,
		"actor", params.Actor,
		"trigger", params.Trigger,
		"status", string(params.Status),
	)
}

func (s *Server) recordAdminAudit(ctx context.Context, action, resourceType, resourceID, resourceName string, detail map[string]any) {
	s.recordAudit(ctx, store.RecordAuditParams{
		Actor:        "admin",
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		ResourceName: resourceName,
		Trigger:      store.AuditTriggerManual,
		Status:       store.AuditStatusSucceeded,
		Detail:       detail,
	})
}
