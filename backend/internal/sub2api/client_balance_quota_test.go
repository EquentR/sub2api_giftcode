package sub2api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAllowedQuotaPlatforms(t *testing.T) {
	require.Len(t, AllowedQuotaPlatforms, 13)
	require.True(t, IsAllowedQuotaPlatform("openai"))
	require.True(t, IsAllowedQuotaPlatform("OPENAI"))
	require.True(t, IsAllowedQuotaPlatform("anthropic"))
	require.True(t, IsAllowedQuotaPlatform("cline"))
	require.False(t, IsAllowedQuotaPlatform("composite"))
	require.False(t, IsAllowedQuotaPlatform("unknown"))
	require.False(t, IsAllowedQuotaPlatform(""))
}

func TestClientUpdateUserBalanceOperations(t *testing.T) {
	var seenBodies []map[string]any
	var seenKeys []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "/api/v1/admin/users/42/balance", r.URL.Path)
		require.Equal(t, "admin-key", r.Header.Get("x-api-key"))
		seenKeys = append(seenKeys, r.Header.Get("Idempotency-Key"))
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(raw, &body))
		seenBodies = append(seenBodies, body)
		writeEnvelope(w, User{
			ID:      42,
			Email:   "alice@example.com",
			Balance: body["balance"].(float64),
		})
	}))
	defer server.Close()

	client := NewClient(server.URL, "admin-key")

	u, err := client.UpdateUserBalance(context.Background(), "key-set", 42, "set", 200, "monthly reset")
	require.NoError(t, err)
	require.Equal(t, float64(200), u.Balance)

	u, err = client.UpdateUserBalance(context.Background(), "key-sub", 42, "subtract", 15.5, "")
	require.NoError(t, err)
	require.Equal(t, 15.5, u.Balance)

	u, err = client.UpdateUserBalance(context.Background(), "key-add", 42, "add", 50, "bonus")
	require.NoError(t, err)
	require.Equal(t, float64(50), u.Balance)

	require.Equal(t, []string{"key-set", "key-sub", "key-add"}, seenKeys)
	require.Equal(t, "set", seenBodies[0]["operation"])
	require.Equal(t, "monthly reset", seenBodies[0]["notes"])
	require.Equal(t, "subtract", seenBodies[1]["operation"])
	_, hasNotes := seenBodies[1]["notes"]
	require.False(t, hasNotes)
	require.Equal(t, "add", seenBodies[2]["operation"])

	_, err = client.UpdateUserBalance(context.Background(), "k", 0, "set", 10, "")
	require.Error(t, err)
	_, err = client.UpdateUserBalance(context.Background(), "k", 42, "invalid", 10, "")
	require.Error(t, err)
	_, err = client.UpdateUserBalance(context.Background(), "k", 42, "set", 0, "")
	require.Error(t, err)
	_, err = client.UpdateUserBalance(context.Background(), "k", 42, "subtract", -5, "")
	require.Error(t, err)
}

func TestClientFindUserByExactEmail(t *testing.T) {
	deletedAt := time.Now().UTC()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/api/v1/admin/users", r.URL.Path)
		require.Equal(t, "admin-key", r.Header.Get("x-api-key"))
		require.Equal(t, "false", r.URL.Query().Get("include_subscriptions"))

		search := r.URL.Query().Get("search")
		page := r.URL.Query().Get("page")
		switch search {
		case "alice@example.com":
			if page == "1" {
				writeEnvelope(w, paginatedEnvelope[User]{
					Items: []User{
						{ID: 1, Email: "super-alice@example.com", Username: "super"},
						{ID: 99, Email: "alice@example.com", Username: "deleted-alice", DeletedAt: &deletedAt},
					},
					Total:    3,
					Page:     1,
					PageSize: 100,
					Pages:    2,
				})
				return
			}
			writeEnvelope(w, paginatedEnvelope[User]{
				Items: []User{
					{ID: 2, Email: "ALICE@example.com", Username: "alice", Balance: 33.5},
				},
				Total:    3,
				Page:     2,
				PageSize: 100,
				Pages:    2,
			})
		case "missing@example.com":
			writeEnvelope(w, paginatedEnvelope[User]{
				Items:    []User{{ID: 3, Email: "not-missing@example.com"}},
				Total:    1,
				Page:     1,
				PageSize: 100,
				Pages:    1,
			})
		case "dup@example.com":
			writeEnvelope(w, paginatedEnvelope[User]{
				Items: []User{
					{ID: 10, Email: "dup@example.com"},
					{ID: 11, Email: "DUP@example.com"},
				},
				Total:    2,
				Page:     1,
				PageSize: 100,
				Pages:    1,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL, "admin-key")

	user, err := client.FindUserByExactEmail(context.Background(), " alice@example.com ")
	require.NoError(t, err)
	require.Equal(t, int64(2), user.ID)
	require.Equal(t, 33.5, user.Balance)

	_, err = client.FindUserByExactEmail(context.Background(), "missing@example.com")
	require.True(t, errors.Is(err, ErrUserNotFound))

	_, err = client.FindUserByExactEmail(context.Background(), "dup@example.com")
	require.True(t, errors.Is(err, ErrDuplicateUserEmail))
}

func TestClientPlatformQuotasCRUDAndReset(t *testing.T) {
	daily := 10.0
	monthly := 100.0
	var putBody string
	var resetBodies []map[string]string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "admin-key", r.Header.Get("x-api-key"))
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users/7/platform-quotas":
			writeEnvelope(w, map[string]any{
				"platform_quotas": []PlatformQuota{
					{
						Platform:        "openai",
						DailyUsageUSD:   2.5,
						DailyLimitUSD:   &daily,
						MonthlyUsageUSD: 20.0,
						MonthlyLimitUSD: &monthly,
					},
				},
			})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/users/7/platform-quotas":
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			putBody = string(raw)
			writeEnvelope(w, map[string]any{
				"platform_quotas": []PlatformQuota{},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/users/7/platform-quotas/reset":
			raw, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var body map[string]string
			require.NoError(t, json.Unmarshal(raw, &body))
			resetBodies = append(resetBodies, body)
			writeEnvelope(w, map[string]any{
				"platform_quotas": []PlatformQuota{
					{
						Platform:      "openai",
						DailyUsageUSD: 0,
						DailyLimitUSD: &daily,
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL, "admin-key")

	quotas, err := client.GetUserPlatformQuotas(context.Background(), 7)
	require.NoError(t, err)
	require.Len(t, quotas, 1)
	require.Equal(t, "openai", quotas[0].Platform)
	require.NotNil(t, quotas[0].DailyLimitUSD)
	require.Equal(t, 10.0, *quotas[0].DailyLimitUSD)

	// Passing nil slice must marshal as empty array [], not null.
	updated, err := client.UpdateUserPlatformQuotas(context.Background(), 7, nil)
	require.NoError(t, err)
	require.Empty(t, updated)
	require.JSONEq(t, `{"quotas":[]}`, putBody)

	resetOut, err := client.ResetUserPlatformQuotaWindow(context.Background(), 7, "openai", "daily")
	require.NoError(t, err)
	require.Len(t, resetOut, 1)
	require.Equal(t, float64(0), resetOut[0].DailyUsageUSD)
	require.Len(t, resetBodies, 1)
	require.Equal(t, "openai", resetBodies[0]["platform"])
	require.Equal(t, "daily", resetBodies[0]["window"])

	_, err = client.ResetUserPlatformQuotaWindow(context.Background(), 7, "unknown", "daily")
	require.Error(t, err)
	_, err = client.ResetUserPlatformQuotaWindow(context.Background(), 7, "openai", "yearly")
	require.Error(t, err)

	// Invalid negative limit rejected and caller slice not mutated
	neg := -5.0
	input := []PlatformQuotaInput{{Platform: "OpenAI", DailyLimitUSD: &neg}}
	_, err = client.UpdateUserPlatformQuotas(context.Background(), 7, input)
	require.Error(t, err)
	require.Equal(t, "OpenAI", input[0].Platform)
}

func TestClientListUsersPage(t *testing.T) {
	deletedAt := time.Now().UTC()
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Equal(t, http.MethodGet, r.Method)
		require.Equal(t, "/api/v1/admin/users", r.URL.Path)
		require.Equal(t, "false", r.URL.Query().Get("include_subscriptions"))
		require.Equal(t, "2", r.URL.Query().Get("page"))
		require.Equal(t, "10", r.URL.Query().Get("page_size"))
		require.Equal(t, "alice", r.URL.Query().Get("search"))

		writeEnvelope(w, paginatedEnvelope[User]{
			Items: []User{
				{ID: 2, Email: "alice@example.com", Username: "alice", Role: "user", Status: "active", Balance: 25},
				{ID: 99, Email: "deleted@example.com", Username: "deleted", DeletedAt: &deletedAt},
			},
			Total:    21,
			Page:     2,
			PageSize: 10,
			Pages:    0,
		})
	}))
	defer server.Close()

	client := NewClient(server.URL, "admin-key")
	out, err := client.ListUsersPage(context.Background(), 2, 10, "  alice ")
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Len(t, out.Items, 1)
	require.Equal(t, int64(2), out.Items[0].ID)
	require.Equal(t, int64(21), out.Total)
	require.Equal(t, 2, out.Page)
	require.Equal(t, 10, out.PageSize)
	require.Equal(t, 3, out.Pages)
}
