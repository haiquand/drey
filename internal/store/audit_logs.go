package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DefaultAuditListLimit bounds ListAudits when the caller does not pass a limit.
const DefaultAuditListLimit = 100

// AuditStatus enumerates terminal audit result states.
type AuditStatus string

const (
	AuditStatusSucceeded       AuditStatus = "succeeded"
	AuditStatusPendingApproval AuditStatus = "pending_approval"
	AuditStatusFailed          AuditStatus = "failed"
	AuditStatusNoop            AuditStatus = "noop"
)

func (s AuditStatus) valid() bool {
	switch s {
	case AuditStatusSucceeded, AuditStatusPendingApproval, AuditStatusFailed, AuditStatusNoop:
		return true
	}
	return false
}

// Audit triggers recorded in audit_logs.trigger.
const (
	AuditTriggerManual  = "manual"
	AuditTriggerWebhook = "webhook"
	AuditTriggerPoll    = "poll"
	AuditTriggerSystem  = "system"
)

func validAuditTrigger(trigger string) bool {
	switch trigger {
	case AuditTriggerManual, AuditTriggerWebhook, AuditTriggerPoll, AuditTriggerSystem:
		return true
	}
	return false
}

const auditLogColumns = `id, actor, action, resource_type, resource_id, resource_name, trigger, status, detail_json, error_msg, duration_ms, created_at`

// AuditLog is one platform-wide control-plane audit record. Detail must never
// contain plaintext secrets; callers are responsible for redacting before
// recording.
type AuditLog struct {
	ID           string
	Actor        string
	Action       string
	ResourceType string
	ResourceID   string
	ResourceName string
	Trigger      string
	Status       AuditStatus
	Detail       map[string]any
	ErrorMsg     string
	DurationMs   int64
	CreatedAt    time.Time
}

// RecordAuditParams describes an audit record to append.
type RecordAuditParams struct {
	Actor        string
	Action       string
	ResourceType string
	ResourceID   string
	ResourceName string
	Trigger      string
	Status       AuditStatus
	Detail       map[string]any
	ErrorMsg     string
	DurationMs   int64
}

// AuditFilter narrows ListAudits. Empty fields match everything.
type AuditFilter struct {
	// ResourceType preserves the original single-type exact filter.
	ResourceType string
	// ResourceTypes matches any of the listed resource types (OR). When both
	// ResourceType and ResourceTypes are set, their union is used.
	ResourceTypes []string
	ResourceID    string
	Action        string
	// Query is a case-insensitive parameterized substring search over action,
	// resource metadata, actor, error message and serialized detail. The audit
	// table is small today, so instr(lower(...)) scans are acceptable; revisit
	// with indexes or SQLite FTS if audit volume grows substantially.
	Query  string
	Limit  int
	Offset int
}

// RecordAudit appends one audit record and returns the stored row.
func (s *Store) RecordAudit(ctx context.Context, params RecordAuditParams) (*AuditLog, error) {
	actor, err := validateText("audit actor", params.Actor)
	if err != nil {
		return nil, err
	}
	action, err := validateText("audit action", params.Action)
	if err != nil {
		return nil, err
	}
	resourceType, err := validateText("audit resource_type", params.ResourceType)
	if err != nil {
		return nil, err
	}
	if !params.Status.valid() {
		return nil, fmt.Errorf("%w: audit status %q must be succeeded, pending_approval, failed or noop",
			ErrInvalid, string(params.Status))
	}
	trigger := strings.TrimSpace(params.Trigger)
	if trigger == "" {
		trigger = AuditTriggerManual
	}
	if !validAuditTrigger(trigger) {
		return nil, fmt.Errorf("%w: audit trigger %q must be manual, webhook, poll or system",
			ErrInvalid, trigger)
	}
	if params.DurationMs < 0 {
		return nil, fmt.Errorf("%w: audit duration_ms must not be negative", ErrInvalid)
	}
	detail, err := normalizeObject("audit detail", params.Detail)
	if err != nil {
		return nil, err
	}
	detailJSON, err := marshalObject("audit detail", detail)
	if err != nil {
		return nil, err
	}
	id, err := newID()
	if err != nil {
		return nil, err
	}
	now := formatTextTimestamp(s.now())
	if _, err := s.db.ExecContext(ctx, `INSERT INTO audit_logs (`+auditLogColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, actor, action, resourceType, strings.TrimSpace(params.ResourceID),
		strings.TrimSpace(params.ResourceName), trigger, string(params.Status),
		detailJSON, strings.TrimSpace(params.ErrorMsg), params.DurationMs, now,
	); err != nil {
		return nil, fmt.Errorf("store: record audit %q: %w", action, classifyError(err))
	}
	return s.getAuditLog(ctx, id)
}

func (s *Store) getAuditLog(ctx context.Context, id string) (*AuditLog, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+auditLogColumns+` FROM audit_logs WHERE id = ?`, id)
	return scanAuditLog(row, id)
}

// ListAudits returns matching audit records newest first.
func (s *Store) ListAudits(ctx context.Context, filter AuditFilter) ([]AuditLog, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = DefaultAuditListLimit
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	where, args := auditFilterWhere(filter)
	query := `SELECT ` + auditLogColumns + ` FROM audit_logs` + where +
		` ORDER BY created_at DESC, id DESC LIMIT ?`
	args = append(args, limit)
	if offset > 0 {
		query += ` OFFSET ?`
		args = append(args, offset)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list audits: %w", classifyError(err))
	}
	defer rows.Close()

	logs := make([]AuditLog, 0, 8)
	for rows.Next() {
		entry, err := scanAuditLog(rows, "")
		if err != nil {
			return nil, err
		}
		logs = append(logs, *entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list audits: %w", err)
	}
	return logs, nil
}

// CountAudits returns how many audit records match the filter, ignoring Limit
// and Offset. It powers the paginated /api/v1/audits total field.
func (s *Store) CountAudits(ctx context.Context, filter AuditFilter) (int, error) {
	where, args := auditFilterWhere(filter)
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_logs`+where, args...).Scan(&total); err != nil {
		return 0, fmt.Errorf("store: count audits: %w", classifyError(err))
	}
	return total, nil
}

func auditFilterResourceTypes(filter AuditFilter) []string {
	seen := make(map[string]struct{})
	types := make([]string, 0, len(filter.ResourceTypes)+1)
	add := func(value string) {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		types = append(types, trimmed)
	}
	add(filter.ResourceType)
	for _, value := range filter.ResourceTypes {
		add(value)
	}
	return types
}

func auditFilterWhere(filter AuditFilter) (string, []any) {
	var conditions []string
	var args []any
	types := auditFilterResourceTypes(filter)
	switch len(types) {
	case 0:
	case 1:
		conditions = append(conditions, "resource_type = ?")
		args = append(args, types[0])
	default:
		placeholders := make([]string, len(types))
		for i, value := range types {
			placeholders[i] = "?"
			args = append(args, value)
		}
		conditions = append(conditions, "resource_type IN ("+strings.Join(placeholders, ", ")+")")
	}
	if value := strings.TrimSpace(filter.ResourceID); value != "" {
		conditions = append(conditions, "resource_id = ?")
		args = append(args, value)
	}
	if value := strings.TrimSpace(filter.Action); value != "" {
		conditions = append(conditions, "action = ?")
		args = append(args, value)
	}
	// Parameterized substring match (no interpolation). Each term is bound as
	// the same ? argument, keeping the query safe and deterministic. Evaluate
	// FTS5/indexes later if audit volume makes full-table scans costly.
	if query := strings.ToLower(strings.TrimSpace(filter.Query)); query != "" {
		conditions = append(conditions, `(
			instr(lower(action), ?) > 0 OR
			instr(lower(resource_name), ?) > 0 OR
			instr(lower(resource_id), ?) > 0 OR
			instr(lower(actor), ?) > 0 OR
			instr(lower(resource_type), ?) > 0 OR
			instr(lower(error_msg), ?) > 0 OR
			instr(lower(detail_json), ?) > 0
		)`)
		for range 7 {
			args = append(args, query)
		}
	}
	if len(conditions) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conditions, " AND "), args
}

func scanAuditLog(row scanner, id string) (*AuditLog, error) {
	var (
		entry              AuditLog
		status, detailJSON string
		createdAt          string
	)
	if err := row.Scan(&entry.ID, &entry.Actor, &entry.Action, &entry.ResourceType,
		&entry.ResourceID, &entry.ResourceName, &entry.Trigger, &status,
		&detailJSON, &entry.ErrorMsg, &entry.DurationMs, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if id == "" {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("store: audit log %q: %w", id, ErrNotFound)
		}
		return nil, fmt.Errorf("store: scan audit log: %w", err)
	}
	entry.Status = AuditStatus(status)
	var err error
	if entry.Detail, err = parseObject("audit detail", detailJSON); err != nil {
		return nil, err
	}
	if entry.CreatedAt, err = parseTextTimestamp("audit log", "created_at", createdAt); err != nil {
		return nil, err
	}
	return &entry, nil
}
