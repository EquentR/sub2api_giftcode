package sub2api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
)

var (
	ErrUserNotFound       = errors.New("sub2api user not found")
	ErrDuplicateUserEmail = errors.New("multiple sub2api users matched exact email")
)

var AllowedQuotaPlatforms = []string{
	"openai",
	"anthropic",
	"gemini",
	"antigravity",
	"grok",
	"kimi",
	"zhipu",
	"deepseek",
	"minimax",
	"opencode_go",
	"typesafe",
	"command_code",
	"cline",
}

var QuotaResetWindows = []string{
	"daily",
	"weekly",
	"monthly",
}

var allowedQuotaPlatformSet = func() map[string]struct{} {
	out := make(map[string]struct{}, len(AllowedQuotaPlatforms))
	for _, platform := range AllowedQuotaPlatforms {
		out[platform] = struct{}{}
	}
	return out
}()

func IsAllowedQuotaPlatform(platform string) bool {
	_, ok := allowedQuotaPlatformSet[strings.ToLower(strings.TrimSpace(platform))]
	return ok
}

func NormalizeQuotaPlatform(platform string) string {
	return strings.ToLower(strings.TrimSpace(platform))
}

type PlatformQuota struct {
	Platform              string     `json:"platform"`
	DailyUsageUSD         float64    `json:"daily_usage_usd"`
	DailyLimitUSD         *float64   `json:"daily_limit_usd"`
	DailyWindowResetsAt   *time.Time `json:"daily_window_resets_at"`
	DailyWindowStart      *time.Time `json:"daily_window_start"`
	WeeklyUsageUSD        float64    `json:"weekly_usage_usd"`
	WeeklyLimitUSD        *float64   `json:"weekly_limit_usd"`
	WeeklyWindowResetsAt  *time.Time `json:"weekly_window_resets_at"`
	WeeklyWindowStart     *time.Time `json:"weekly_window_start"`
	MonthlyUsageUSD       float64    `json:"monthly_usage_usd"`
	MonthlyLimitUSD       *float64   `json:"monthly_limit_usd"`
	MonthlyWindowResetsAt *time.Time `json:"monthly_window_resets_at"`
	MonthlyWindowStart    *time.Time `json:"monthly_window_start"`
}

type PlatformQuotaInput struct {
	Platform        string   `json:"platform"`
	DailyLimitUSD   *float64 `json:"daily_limit_usd"`
	WeeklyLimitUSD  *float64 `json:"weekly_limit_usd"`
	MonthlyLimitUSD *float64 `json:"monthly_limit_usd"`
}

type platformQuotasResponse struct {
	PlatformQuotas []PlatformQuota `json:"platform_quotas"`
}

func (c *Client) UpdateUserBalance(ctx context.Context, idempotencyKey string, userID int64, operation string, amount float64, notes string) (*User, error) {
	if userID <= 0 {
		return nil, fmt.Errorf("user ID must be positive")
	}
	op := strings.ToLower(strings.TrimSpace(operation))
	switch op {
	case "set", "add", "subtract":
	default:
		return nil, fmt.Errorf("unsupported balance operation: %q", operation)
	}
	if math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 {
		return nil, fmt.Errorf("balance amount must be positive")
	}
	var out User
	body := map[string]any{
		"balance":   amount,
		"operation": op,
	}
	if trimmed := strings.TrimSpace(notes); trimmed != "" {
		body["notes"] = trimmed
	}
	if err := c.postJSON(ctx, fmt.Sprintf("/api/v1/admin/users/%d/balance", userID), map[string]string{
		"x-api-key":       c.AdminAPIKey,
		"Idempotency-Key": idempotencyKey,
	}, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) FindUserByExactEmail(ctx context.Context, email string) (*User, error) {
	target := strings.TrimSpace(email)
	if target == "" {
		return nil, fmt.Errorf("email is required")
	}
	const pageSize = 100
	page := 1
	matches := make([]User, 0, 1)
	for {
		var pageData paginatedEnvelope[User]
		path := fmt.Sprintf("/api/v1/admin/users?search=%s&page=%d&page_size=%d&include_subscriptions=false", url.QueryEscape(target), page, pageSize)
		if err := c.getJSONWithHeaders(ctx, path, map[string]string{"x-api-key": c.AdminAPIKey}, &pageData); err != nil {
			return nil, err
		}
		for _, item := range pageData.Items {
			if item.DeletedAt != nil {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(item.Email), target) {
				matches = append(matches, item)
			}
		}
		if len(pageData.Items) == 0 || (pageData.Pages > 0 && page >= pageData.Pages) || (pageData.Pages <= 0 && int64(page*pageSize) >= pageData.Total) {
			break
		}
		page++
	}
	if len(matches) == 0 {
		return nil, ErrUserNotFound
	}
	if len(matches) > 1 {
		return nil, ErrDuplicateUserEmail
	}
	matched := matches[0]
	return &matched, nil
}

func (c *Client) GetUserPlatformQuotas(ctx context.Context, userID int64) ([]PlatformQuota, error) {
	if userID <= 0 {
		return nil, fmt.Errorf("user ID must be positive")
	}
	var out platformQuotasResponse
	path := fmt.Sprintf("/api/v1/admin/users/%d/platform-quotas", userID)
	if err := c.getJSONWithHeaders(ctx, path, map[string]string{"x-api-key": c.AdminAPIKey}, &out); err != nil {
		return nil, err
	}
	if out.PlatformQuotas == nil {
		return []PlatformQuota{}, nil
	}
	return out.PlatformQuotas, nil
}

func (c *Client) UpdateUserPlatformQuotas(ctx context.Context, userID int64, quotas []PlatformQuotaInput) ([]PlatformQuota, error) {
	if userID <= 0 {
		return nil, fmt.Errorf("user ID must be positive")
	}
	payloadQuotas := make([]PlatformQuotaInput, 0, len(quotas))
	for _, q := range quotas {
		normalized := NormalizeQuotaPlatform(q.Platform)
		if !IsAllowedQuotaPlatform(normalized) {
			return nil, fmt.Errorf("unsupported quota platform: %q", q.Platform)
		}
		if err := validateQuotaLimitPtr("daily_limit_usd", q.DailyLimitUSD); err != nil {
			return nil, err
		}
		if err := validateQuotaLimitPtr("weekly_limit_usd", q.WeeklyLimitUSD); err != nil {
			return nil, err
		}
		if err := validateQuotaLimitPtr("monthly_limit_usd", q.MonthlyLimitUSD); err != nil {
			return nil, err
		}
		payloadQuotas = append(payloadQuotas, PlatformQuotaInput{
			Platform:        normalized,
			DailyLimitUSD:   q.DailyLimitUSD,
			WeeklyLimitUSD:  q.WeeklyLimitUSD,
			MonthlyLimitUSD: q.MonthlyLimitUSD,
		})
	}
	var out platformQuotasResponse
	path := fmt.Sprintf("/api/v1/admin/users/%d/platform-quotas", userID)
	body := map[string]any{
		"quotas": payloadQuotas,
	}
	if err := c.putJSON(ctx, path, map[string]string{"x-api-key": c.AdminAPIKey}, body, &out); err != nil {
		return nil, err
	}
	if out.PlatformQuotas == nil {
		return []PlatformQuota{}, nil
	}
	return out.PlatformQuotas, nil
}

func (c *Client) ResetUserPlatformQuotaWindow(ctx context.Context, userID int64, platform string, window string) ([]PlatformQuota, error) {
	if userID <= 0 {
		return nil, fmt.Errorf("user ID must be positive")
	}
	normalizedPlatform := NormalizeQuotaPlatform(platform)
	if !IsAllowedQuotaPlatform(normalizedPlatform) {
		return nil, fmt.Errorf("unsupported quota platform: %q", platform)
	}
	normalizedWindow := strings.ToLower(strings.TrimSpace(window))
	switch normalizedWindow {
	case "daily", "weekly", "monthly":
	default:
		return nil, fmt.Errorf("unsupported quota reset window: %q", window)
	}
	var out platformQuotasResponse
	path := fmt.Sprintf("/api/v1/admin/users/%d/platform-quotas/reset", userID)
	body := map[string]string{
		"platform": normalizedPlatform,
		"window":   normalizedWindow,
	}
	if err := c.postJSON(ctx, path, map[string]string{"x-api-key": c.AdminAPIKey}, body, &out); err != nil {
		return nil, err
	}
	if out.PlatformQuotas == nil {
		return []PlatformQuota{}, nil
	}
	return out.PlatformQuotas, nil
}

func validateQuotaLimitPtr(name string, v *float64) error {
	if v == nil {
		return nil
	}
	if math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 {
		return fmt.Errorf("%s must be non-negative and finite", name)
	}
	return nil
}
