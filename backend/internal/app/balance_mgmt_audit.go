package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"sub2api-giftcode/backend/internal/models"
)

type appContextKey string

const auditClientIPContextKey appContextKey = "audit_client_ip"

func WithAuditClientIP(ctx context.Context, ip string) context.Context {
	trimmed := strings.TrimSpace(ip)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, auditClientIPContextKey, trimmed)
}

func auditClientIPFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(auditClientIPContextKey).(string)
	return strings.TrimSpace(v)
}

type BalanceMgmtAuditInput struct {
	Category     string
	Action       string
	ActorType    string
	ActorID      int64
	ActorLabel   string
	TargetType   string
	TargetID     string
	TargetLabel  string
	Summary      string
	BeforeJSON   string
	AfterJSON    string
	MetadataJSON string
	Status       string
	ErrorMessage string
	ClientIP     string
}

type BalanceMgmtAuditFilter struct {
	Category string
	Action   string
	Actor    string
	Status   string
	Search   string
	StartAt  *time.Time
	EndAt    *time.Time
	Page     int
	PageSize int
}

type BalanceMgmtAuditPage struct {
	Items    []models.BalanceMgmtAuditLog `json:"items"`
	Total    int64                        `json:"total"`
	Page     int                          `json:"page"`
	PageSize int                          `json:"page_size"`
	Pages    int                          `json:"pages"`
}

func (s *Service) RecordBalanceMgmtAuditLog(ctx context.Context, input BalanceMgmtAuditInput) error {
	if s.db() == nil {
		return errors.New("database not configured")
	}
	category := strings.TrimSpace(input.Category)
	action := strings.TrimSpace(input.Action)
	actorType := strings.TrimSpace(input.ActorType)
	status := strings.TrimSpace(input.Status)
	if category == "" || action == "" {
		return ErrBadRequest
	}
	if actorType == "" {
		actorType = models.AuditActorAdmin
	}
	if status == "" {
		status = models.AuditStatusSuccess
	}
	clientIP := strings.TrimSpace(input.ClientIP)
	if clientIP == "" {
		clientIP = auditClientIPFromContext(ctx)
	}
	now := formatTime(s.now())
	_, err := s.db().ExecContext(context.WithoutCancel(ctx), `
INSERT INTO balance_mgmt_audit_logs (
  category, action, actor_type, actor_id, actor_label,
  target_type, target_id, target_label, summary,
  before_json, after_json, metadata_json,
  status, error_message, client_ip, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`,
		category,
		action,
		actorType,
		input.ActorID,
		strings.TrimSpace(input.ActorLabel),
		strings.TrimSpace(input.TargetType),
		strings.TrimSpace(input.TargetID),
		strings.TrimSpace(input.TargetLabel),
		strings.TrimSpace(input.Summary),
		strings.TrimSpace(input.BeforeJSON),
		strings.TrimSpace(input.AfterJSON),
		strings.TrimSpace(input.MetadataJSON),
		status,
		strings.TrimSpace(input.ErrorMessage),
		clientIP,
		now,
	)
	return err
}

func (s *Service) recordAuditBestEffort(ctx context.Context, input BalanceMgmtAuditInput) {
	_ = s.RecordBalanceMgmtAuditLog(ctx, input)
}

func (s *Service) ListBalanceMgmtAuditLogs(ctx context.Context, filter BalanceMgmtAuditFilter) (*BalanceMgmtAuditPage, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	page, pageSize := normalizePagination(filter.Page, filter.PageSize, 20, 100)

	clauses := make([]string, 0, 8)
	args := make([]any, 0, 12)
	if v := strings.TrimSpace(filter.Category); v != "" {
		clauses = append(clauses, "category = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Action); v != "" {
		clauses = append(clauses, "action = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Status); v != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Actor); v != "" {
		like := likeContainsPattern(v)
		clauses = append(clauses, `(actor_label LIKE ? ESCAPE '\' OR CAST(actor_id AS TEXT) = ?)`)
		args = append(args, like, v)
	}
	if v := strings.TrimSpace(filter.Search); v != "" {
		like := likeContainsPattern(v)
		clauses = append(clauses, `(summary LIKE ? ESCAPE '\' OR target_label LIKE ? ESCAPE '\' OR target_id LIKE ? ESCAPE '\' OR actor_label LIKE ? ESCAPE '\' OR error_message LIKE ? ESCAPE '\')`)
		args = append(args, like, like, like, like, like)
	}
	if filter.StartAt != nil {
		clauses = append(clauses, "julianday(created_at) >= julianday(?)")
		args = append(args, formatTime(*filter.StartAt))
	}
	if filter.EndAt != nil {
		clauses = append(clauses, "julianday(created_at) <= julianday(?)")
		args = append(args, formatTime(*filter.EndAt))
	}

	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = "WHERE " + strings.Join(clauses, " AND ")
	}

	var total int64
	if err := s.db().QueryRowContext(ctx, `SELECT COUNT(1) FROM balance_mgmt_audit_logs `+whereSQL, args...).Scan(&total); err != nil {
		return nil, err
	}

	offset := (page - 1) * pageSize
	queryArgs := append(append([]any(nil), args...), pageSize, offset)
	rows, err := s.db().QueryContext(ctx, `
SELECT id, category, action, actor_type, actor_id, actor_label,
       target_type, target_id, target_label, summary,
       before_json, after_json, metadata_json,
       status, error_message, client_ip, created_at
FROM balance_mgmt_audit_logs
`+whereSQL+`
ORDER BY id DESC
LIMIT ? OFFSET ?
`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]models.BalanceMgmtAuditLog, 0)
	for rows.Next() {
		var item models.BalanceMgmtAuditLog
		var createdAtRaw string
		if err := rows.Scan(
			&item.ID,
			&item.Category,
			&item.Action,
			&item.ActorType,
			&item.ActorID,
			&item.ActorLabel,
			&item.TargetType,
			&item.TargetID,
			&item.TargetLabel,
			&item.Summary,
			&item.BeforeJSON,
			&item.AfterJSON,
			&item.MetadataJSON,
			&item.Status,
			&item.ErrorMessage,
			&item.ClientIP,
			&createdAtRaw,
		); err != nil {
			return nil, err
		}
		item.CreatedAt, err = parseNonNullTime(createdAtRaw)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return &BalanceMgmtAuditPage{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    calcTotalPages(total, pageSize),
	}, nil
}

func normalizePagination(page, pageSize, defaultSize, maxSize int) (int, int) {
	if page <= 0 {
		page = 1
	}
	if page > 100000 {
		page = 100000
	}
	if pageSize <= 0 {
		pageSize = defaultSize
	}
	if maxSize > 0 && pageSize > maxSize {
		pageSize = maxSize
	}
	return page, pageSize
}

func likeContainsPattern(raw string) string {
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(raw)
	return "%" + escaped + "%"
}

func validateMaxRunes(field, val string, max int) error {
	if utf8.RuneCountInString(val) > max {
		return withStableReason(ErrBadRequest, field+" exceeds maximum length")
	}
	return nil
}

func calcTotalPages(total int64, pageSize int) int {
	if total <= 0 || pageSize <= 0 {
		return 0
	}
	return int((total + int64(pageSize) - 1) / int64(pageSize))
}

func decodeInt64SliceJSON(raw string) ([]int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []int64{}, nil
	}
	var out []int64
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, err
	}
	if out == nil {
		return []int64{}, nil
	}
	return out, nil
}

func decodeStringSliceJSON(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}, nil
	}
	var out []string
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, err
	}
	if out == nil {
		return []string{}, nil
	}
	return out, nil
}

func dedupInt64Slice(items []int64) []int64 {
	if len(items) == 0 {
		return []int64{}
	}
	seen := make(map[int64]struct{}, len(items))
	out := make([]int64, 0, len(items))
	for _, id := range items {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}
