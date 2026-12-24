package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAuditLogRecordListFiltersAndOrdering(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s, err := Open(ctx, testDBPath(t), WithSecretKey(testKey(t)), WithClock(clock))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer s.Close()

	first, err := s.RecordAudit(ctx, RecordAuditParams{
		Actor:        " admin ",
		Action:       " sync.plan ",
		ResourceType: " git_sync ",
		ResourceID:   " sync-1 ",
		ResourceName: " prod ",
		Status:       AuditStatusSucceeded,
		Detail:       map[string]any{"commit": "abc", "creates": float64(2)},
		DurationMs:   12,
	})
	if err != nil {
		t.Fatalf("RecordAudit(first) error = %v", err)
	}
	if len(first.ID) != 32 || first.Actor != "admin" || first.Action != "sync.plan" ||
		first.ResourceType != "git_sync" || first.ResourceID != "sync-1" ||
		first.ResourceName != "prod" || first.Trigger != AuditTriggerManual ||
		first.Status != AuditStatusSucceeded || first.DurationMs != 12 ||
		!first.CreatedAt.Equal(now) || first.Detail["commit"] != "abc" {
		t.Fatalf("first audit = %+v", first)
	}

	now = now.Add(time.Minute)
	second, err := s.RecordAudit(ctx, RecordAuditParams{
		Actor:        "gitops:prod",
		Action:       "sync.apply",
		ResourceType: "git_sync",
		ResourceID:   "sync-1",
		ResourceName: "prod",
		Trigger:      AuditTriggerWebhook,
		Status:       AuditStatusFailed,
		Detail:       map[string]any{"deletes": float64(1)},
		ErrorMsg:     "  deletion needs approval  ",
		DurationMs:   45,
	})
	if err != nil {
		t.Fatalf("RecordAudit(second) error = %v", err)
	}
	if second.Trigger != AuditTriggerWebhook || second.Status != AuditStatusFailed ||
		second.ErrorMsg != "deletion needs approval" || second.Detail["deletes"] != float64(1) {
		t.Fatalf("second audit = %+v", second)
	}

	now = now.Add(time.Minute)
	third, err := s.RecordAudit(ctx, RecordAuditParams{
		Actor:        "webhook:github",
		Action:       "sync.plan",
		ResourceType: "repository",
		ResourceID:   "repo-1",
		Trigger:      AuditTriggerPoll,
		Status:       AuditStatusPendingApproval,
		Detail:       nil,
	})
	if err != nil {
		t.Fatalf("RecordAudit(third) error = %v", err)
	}
	if third.Detail == nil || len(third.Detail) != 0 {
		t.Fatalf("nil detail should become empty object: %+v", third.Detail)
	}

	all, err := s.ListAudits(ctx, AuditFilter{})
	if err != nil {
		t.Fatalf("ListAudits(all) error = %v", err)
	}
	if len(all) != 3 || all[0].ID != third.ID || all[1].ID != second.ID || all[2].ID != first.ID {
		t.Fatalf("ListAudits(all) order = %+v", all)
	}
	byResource, err := s.ListAudits(ctx, AuditFilter{ResourceType: "git_sync", ResourceID: "sync-1"})
	if err != nil || len(byResource) != 2 || byResource[0].ID != second.ID || byResource[1].ID != first.ID {
		t.Fatalf("ListAudits(resource) = %+v, %v", byResource, err)
	}
	byAction, err := s.ListAudits(ctx, AuditFilter{Action: "sync.plan"})
	if err != nil || len(byAction) != 2 {
		t.Fatalf("ListAudits(action) = %+v, %v", byAction, err)
	}
	limited, err := s.ListAudits(ctx, AuditFilter{Limit: 1})
	if err != nil || len(limited) != 1 || limited[0].ID != third.ID {
		t.Fatalf("ListAudits(limit 1) = %+v, %v", limited, err)
	}
}

func TestAuditLogValidation(t *testing.T) {
	t.Parallel()
	s := openTestStore(t)
	ctx := context.Background()
	valid := RecordAuditParams{
		Actor: "admin", Action: "repo.create", ResourceType: "repository",
		Status: AuditStatusSucceeded,
	}
	tests := map[string]struct {
		mutate func(*RecordAuditParams)
	}{
		"empty actor":        {func(p *RecordAuditParams) { p.Actor = " " }},
		"empty action":       {func(p *RecordAuditParams) { p.Action = "" }},
		"empty resource":     {func(p *RecordAuditParams) { p.ResourceType = "" }},
		"invalid status":     {func(p *RecordAuditParams) { p.Status = "running" }},
		"invalid trigger":    {func(p *RecordAuditParams) { p.Trigger = "cron" }},
		"negative duration":  {func(p *RecordAuditParams) { p.DurationMs = -1 }},
		"invalid detail key": {func(p *RecordAuditParams) { p.Detail = map[string]any{"": "x"} }},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			params := valid
			tc.mutate(&params)
			if _, err := s.RecordAudit(ctx, params); !errors.Is(err, ErrInvalid) {
				t.Fatalf("RecordAudit() error = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestAuditLogMultiTypeAndKeywordFilters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s, err := Open(ctx, testDBPath(t), WithSecretKey(testKey(t)), WithClock(clock))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer s.Close()

	records := []RecordAuditParams{
		{
			Actor: "admin", Action: "repo.create", ResourceType: "repository",
			ResourceID: "repo-1", ResourceName: "prod-repo", Status: AuditStatusSucceeded,
			Detail: map[string]any{"name": "prod-repo"},
		},
		{
			Actor: "admin", Action: "token.create", ResourceType: "repo_token",
			ResourceID: "tok-1", ResourceName: "laptop-token", Status: AuditStatusSucceeded,
			Detail: map[string]any{"prefix": "drey_rp_abc"},
		},
		{
			Actor: "gitops:prod", Action: "token.revoke", ResourceType: "repo_token",
			ResourceID: "tok-2", ResourceName: "old-token", Status: AuditStatusFailed,
			Trigger: AuditTriggerSystem, ErrorMsg: "rotation pending approval",
			Detail: map[string]any{"marker": "detail-marker"},
		},
		{
			Actor: "admin", Action: "api_token.create", ResourceType: "owner_api_token",
			ResourceID: "pat-1", ResourceName: "ci-token", Status: AuditStatusSucceeded,
		},
		{
			Actor: "admin", Action: "settings.notifications.update", ResourceType: "app_setting",
			ResourceID: "notify", ResourceName: "global_notification_webhook",
			Trigger: AuditTriggerPoll, Status: AuditStatusSucceeded,
			Detail: map[string]any{"channel": "alerts"},
		},
	}
	for _, params := range records {
		now = now.Add(time.Minute)
		if _, err := s.RecordAudit(ctx, params); err != nil {
			t.Fatalf("RecordAudit(%s) error = %v", params.Action, err)
		}
	}

	filter := AuditFilter{ResourceTypes: []string{"repository", "repo_token"}}
	total, err := s.CountAudits(ctx, filter)
	if err != nil || total != 3 {
		t.Fatalf("CountAudits(multi type) = %d, %v, want 3", total, err)
	}
	page, err := s.ListAudits(ctx, AuditFilter{
		ResourceTypes: []string{"repository", "repo_token"},
		Limit:         1,
		Offset:        1,
	})
	if err != nil || len(page) != 1 || page[0].Action != "token.create" {
		t.Fatalf("ListAudits(multi type page) = %+v, %v, want token.create", page, err)
	}
	legacy, err := s.ListAudits(ctx, AuditFilter{ResourceType: "repository"})
	if err != nil || len(legacy) != 1 || legacy[0].Action != "repo.create" {
		t.Fatalf("ListAudits(legacy single type) = %+v, %v", legacy, err)
	}

	query := strings.ToLower("ROTATION")
	queryTotal, err := s.CountAudits(ctx, AuditFilter{Query: query})
	if err != nil || queryTotal != 1 {
		t.Fatalf("CountAudits(query error) = %d, %v, want 1", queryTotal, err)
	}
	byDetail, err := s.ListAudits(ctx, AuditFilter{Query: "DETAIL-MARKER"})
	if err != nil || len(byDetail) != 1 || byDetail[0].Action != "token.revoke" {
		t.Fatalf("ListAudits(query detail) = %+v, %v", byDetail, err)
	}
	byActor, err := s.ListAudits(ctx, AuditFilter{Query: "GITOPS:PROD"})
	if err != nil || len(byActor) != 1 || byActor[0].Action != "token.revoke" {
		t.Fatalf("ListAudits(query actor) = %+v, %v", byActor, err)
	}
	combinedTotal, err := s.CountAudits(ctx, AuditFilter{
		ResourceTypes: []string{"repository", "repo_token"},
		Query:         "TOKEN",
	})
	if err != nil || combinedTotal != 2 {
		t.Fatalf("CountAudits(multi type + query) = %d, %v, want 2", combinedTotal, err)
	}
}
