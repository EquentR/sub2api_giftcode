package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"sub2api-giftcode/backend/internal/db"
	"sub2api-giftcode/backend/internal/models"
	"sub2api-giftcode/backend/internal/sub2api"
)

type mockQuotaSub2API struct {
	mu         sync.Mutex
	users      []sub2api.User
	quotas     map[int64][]sub2api.PlatformQuota
	resetCalls []string
}

func (m *mockQuotaSub2API) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users":
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"items":     m.users,
				"total":     len(m.users),
				"page":      1,
				"page_size": 100,
				"pages":     1,
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/platform-quotas"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/platform-quotas", &id)
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"platform_quotas": m.quotas[id],
			})
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/platform-quotas"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/platform-quotas", &id)
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Quotas []sub2api.PlatformQuotaInput `json:"quotas"`
			}
			_ = json.Unmarshal(raw, &body)
			updated := make([]sub2api.PlatformQuota, 0, len(body.Quotas))
			for _, q := range body.Quotas {
				updated = append(updated, sub2api.PlatformQuota{
					Platform:        q.Platform,
					DailyLimitUSD:   q.DailyLimitUSD,
					WeeklyLimitUSD:  q.WeeklyLimitUSD,
					MonthlyLimitUSD: q.MonthlyLimitUSD,
				})
			}
			m.quotas[id] = updated
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"platform_quotas": updated,
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/platform-quotas/reset"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/platform-quotas/reset", &id)
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Platform string `json:"platform"`
				Window   string `json:"window"`
			}
			_ = json.Unmarshal(raw, &body)
			m.resetCalls = append(m.resetCalls, fmt.Sprintf("%d:%s:%s", id, body.Platform, body.Window))
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"platform_quotas": m.quotas[id],
			})
		default:
			http.NotFound(w, r)
		}
	})
}

func ptrFloat(v float64) *float64 {
	return &v
}

func TestBatchSetPlatformQuotasMergeAndValidation(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := &mockQuotaSub2API{
		users: []sub2api.User{
			{ID: 1, Email: "admin@example.com", Role: "admin", Status: "active"},
			{ID: 2, Email: "u2@example.com", Role: "user", Status: "active"},
			{ID: 3, Email: "u3@example.com", Role: "user", Status: "active"},
		},
		quotas: map[int64][]sub2api.PlatformQuota{
			2: {
				{Platform: "openai", DailyLimitUSD: ptrFloat(10), WeeklyLimitUSD: ptrFloat(50), MonthlyLimitUSD: ptrFloat(200)},
				{Platform: "anthropic", DailyLimitUSD: ptrFloat(20)},
			},
			3: {
				{Platform: "anthropic", MonthlyLimitUSD: ptrFloat(80)},
			},
		},
	}
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	// Reject explicit 0 limit (temporarily unsupported per spec)
	_, err = svc.RunBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		Patches: []PlatformQuotaPatch{
			{Platform: "openai", Daily: PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(0)}},
		},
		TargetScope: models.TargetScopeAll,
	})
	require.True(t, errors.Is(err, ErrBadRequest))

	// Merge update: set openai daily=15, clear monthly, keep weekly unchanged; keep anthropic untouched!
	batch, err := svc.RunBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		Patches: []PlatformQuotaPatch{
			{
				Platform: "openai",
				Daily:    PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(15)},
				Weekly:   PlatformLimitDimension{Op: models.QuotaOpUnchanged},
				Monthly:  PlatformLimitDimension{Op: models.QuotaOpClear},
			},
		},
		TargetScope:     models.TargetScopeAll,
		ExcludeAdmin:    true,
		ExcludeDisabled: true,
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, batch.Status)
	require.Equal(t, 2, batch.SucceededUsers)

	// User 2: openai keeps weekly=50, daily updated to 15, monthly cleared to nil; anthropic preserved!
	u2Quotas := mock.quotas[2]
	require.Len(t, u2Quotas, 2)
	require.Equal(t, "openai", u2Quotas[0].Platform)
	require.Equal(t, 15.0, *u2Quotas[0].DailyLimitUSD)
	require.Equal(t, 50.0, *u2Quotas[0].WeeklyLimitUSD)
	require.Nil(t, u2Quotas[0].MonthlyLimitUSD)
	require.Equal(t, "anthropic", u2Quotas[1].Platform)
	require.Equal(t, 20.0, *u2Quotas[1].DailyLimitUSD)

	// User 3: openai added with daily=15, anthropic preserved
	u3Quotas := mock.quotas[3]
	require.Len(t, u3Quotas, 2)
	require.Equal(t, "anthropic", u3Quotas[0].Platform)
	require.Equal(t, "openai", u3Quotas[1].Platform)
	require.Equal(t, 15.0, *u3Quotas[1].DailyLimitUSD)

	// Clear all limits of anthropic on user 2 -> anthropic row removed from PUT payload
	_, err = svc.RunBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		Patches: []PlatformQuotaPatch{
			{
				Platform: "anthropic",
				Daily:    PlatformLimitDimension{Op: models.QuotaOpClear},
				Weekly:   PlatformLimitDimension{Op: models.QuotaOpClear},
				Monthly:  PlatformLimitDimension{Op: models.QuotaOpClear},
			},
		},
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{2},
	})
	require.NoError(t, err)
	require.Len(t, mock.quotas[2], 1)
	require.Equal(t, "openai", mock.quotas[2][0].Platform)

	// Audit log recorded
	audits, err := svc.ListBalanceMgmtAuditLogs(ctx, BalanceMgmtAuditFilter{
		Category: models.AuditCategoryPlatformQuota,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), audits.Total)
}

func TestBatchResetPlatformQuotasAllWindowsAndSkipUnconfigured(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := &mockQuotaSub2API{
		users: []sub2api.User{
			{ID: 2, Email: "u2@example.com", Role: "user", Status: "active"},
			{ID: 3, Email: "u3@example.com", Role: "user", Status: "active"},
		},
		quotas: map[int64][]sub2api.PlatformQuota{
			2: {{Platform: "openai", DailyLimitUSD: ptrFloat(10)}, {Platform: "gemini", MonthlyLimitUSD: ptrFloat(50)}},
			3: {},
		},
	}
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	// Reset with empty platforms -> resets ALL configured platforms on user 2, skips user 3
	batch, err := svc.RunBatchResetPlatformQuotas(ctx, admin, BatchResetPlatformQuotasInput{
		TargetScope:     models.TargetScopeAll,
		ExcludeAdmin:    true,
		ExcludeDisabled: true,
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, batch.Status)
	require.Equal(t, 1, batch.SucceededUsers)
	require.Equal(t, 1, batch.SkippedUsers)
	require.Equal(t, []string{
		"2:openai:daily", "2:openai:weekly", "2:openai:monthly",
		"2:gemini:daily", "2:gemini:weekly", "2:gemini:monthly",
	}, mock.resetCalls)

	details, err := svc.ListPlatformQuotaBatchDetails(ctx, batch.ID)
	require.NoError(t, err)
	require.Len(t, details, 2)
	require.Equal(t, models.ItemStatusSuccess, details[0].Status)
	require.Equal(t, models.ItemStatusSkipped, details[1].Status)
}
