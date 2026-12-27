package news

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
)

const (
	defaultHTTPTimeout      = 6 * time.Second
	defaultMaxResponseBytes = 4 << 20 // 4 MiB safety cap per upstream response
	defaultPreviewMaxRunes  = 280
	defaultUserAgent        = "Mozilla/5.0 (compatible; BASEWealthNewsBot/1.0)"
)

func defaultHTTPClient() *http.Client {
	return &http.Client{Timeout: defaultHTTPTimeout}
}

// DefaultConfig holds optional credentials and overrides when constructing the default news providers.
// Google News RSS, Google News AR RSS, Yahoo Finance RSS, and GDELT require no API keys.
type DefaultConfig struct {
	GuardianAPIKey     string
	FinnhubAPIKey      string
	MarketauxAPIKey    string
	AlphaVantageAPIKey string
	GNewsAPIKey        string
	AlpacaAPIKey       string
	AlpacaAPISecret    string
	HTTPClient         *http.Client
	Clock              func() time.Time
}

// NewDefaultProviders registers every supported free news source (optional key-based providers auto-disable
// when their environment variable is empty).
func NewDefaultProviders(cfg DefaultConfig) []outbound.NewsProvider {
	return []outbound.NewsProvider{
		NewGoogleNewsClient(cfg.HTTPClient, "", cfg.Clock),
		NewGoogleNewsARClient(cfg.HTTPClient, "", cfg.Clock),
		NewYahooFinanceClient(cfg.HTTPClient, "", cfg.Clock),
		NewGDELTClient(cfg.HTTPClient, "", cfg.Clock),
		NewGuardianClient(cfg.HTTPClient, "", cfg.GuardianAPIKey, cfg.Clock),
		NewFinnhubClient(cfg.HTTPClient, "", cfg.FinnhubAPIKey, cfg.Clock),
		NewMarketauxClient(cfg.HTTPClient, "", cfg.MarketauxAPIKey, cfg.Clock),
		NewAlphaVantageClient(cfg.HTTPClient, "", cfg.AlphaVantageAPIKey, cfg.Clock),
		NewGNewsClient(cfg.HTTPClient, "", cfg.GNewsAPIKey, cfg.Clock),
		NewAlpacaNewsClient(cfg.HTTPClient, "", cfg.AlpacaAPIKey, cfg.AlpacaAPISecret, cfg.Clock),
	}
}

// ProviderError carries structured failure information from an upstream news source
// (including HTTP status and rate-limit Retry-After hints) without exposing secrets.
type ProviderError struct {
	Provider    model.NewsProvider
	StatusCode  int
	RateLimited bool
	RetryAfter  time.Duration
	Message     string
	Err         error
}

func (e *ProviderError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("%s: %s", e.Provider, e.Message)
	}
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", e.Provider, e.Err)
	}
	return fmt.Sprintf("%s: request failed", e.Provider)
}

func (e *ProviderError) Unwrap() error {
	return e.Err
}

// IsRateLimited implements outbound.RateLimitedError.
func (e *ProviderError) IsRateLimited() bool {
	return e.RateLimited
}

// RetryAfterDuration implements outbound.RateLimitedError.
func (e *ProviderError) RetryAfterDuration() time.Duration {
	return e.RetryAfter
}

// IsRateLimited reports whether err represents an HTTP 429 or explicit upstream rate-limit rejection.
func IsRateLimited(err error) bool {
	_, ok := outbound.RateLimitInfo(err)
	return ok
}

// RetryAfterDuration extracts an upstream Retry-After duration if present on err.
func RetryAfterDuration(err error) time.Duration {
	if d, ok := outbound.RateLimitInfo(err); ok {
		return d
	}
	return 0
}

func sanitizeErrorMessage(msg string, secrets ...string) string {
	for _, secret := range secrets {
		if secret != "" {
			msg = strings.ReplaceAll(msg, secret, "[REDACTED]")
		}
	}
	return strings.TrimSpace(msg)
}

func parseRetryAfter(header string, now time.Time) time.Duration {
	raw := strings.TrimSpace(header)
	if raw == "" {
		return 0
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(raw); err == nil {
		if d := when.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func doGet(ctx context.Context, client *http.Client, provider model.NewsProvider, rawURL, secret string, now time.Time) ([]byte, error) {
	return doGetWithHeaders(ctx, client, provider, rawURL, nil, now, secret)
}

func doGetWithHeaders(
	ctx context.Context,
	client *http.Client,
	provider model.NewsProvider,
	rawURL string,
	headers map[string]string,
	now time.Time,
	secrets ...string,
) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, &ProviderError{
			Provider: provider,
			Message:  sanitizeErrorMessage(err.Error(), secrets...),
		}
	}
	req.Header.Set("User-Agent", defaultUserAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, &ProviderError{
			Provider: provider,
			Message:  sanitizeErrorMessage(err.Error(), secrets...),
			Err:      err,
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusTooManyRequests {
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), now)
		msg := "rate limited (HTTP 429)"
		if retryAfter > 0 {
			msg = fmt.Sprintf("rate limited (HTTP 429, retry after %s)", retryAfter.Round(time.Second))
		}
		return nil, &ProviderError{
			Provider:    provider,
			StatusCode:  resp.StatusCode,
			RateLimited: true,
			RetryAfter:  retryAfter,
			Message:     msg,
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &ProviderError{
			Provider:   provider,
			StatusCode: resp.StatusCode,
			Message:    fmt.Sprintf("unexpected HTTP status %d", resp.StatusCode),
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, defaultMaxResponseBytes+1))
	if err != nil {
		return nil, &ProviderError{
			Provider: provider,
			Message:  sanitizeErrorMessage(err.Error(), secrets...),
			Err:      err,
		}
	}
	if len(body) > defaultMaxResponseBytes {
		return nil, &ProviderError{
			Provider: provider,
			Message:  "response body exceeded maximum allowed size",
		}
	}
	return body, nil
}

func stripHTML(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	inTag := false
	for _, r := range raw {
		switch r {
		case '<':
			inTag = true
			b.WriteByte(' ')
		case '>':
			inTag = false
		default:
			if !inTag {
				b.WriteRune(r)
			}
		}
	}
	return strings.Join(strings.Fields(html.UnescapeString(b.String())), " ")
}

func truncatePreview(raw string, maxRunes int) *string {
	cleaned := stripHTML(raw)
	if cleaned == "" {
		return nil
	}
	if maxRunes <= 0 {
		maxRunes = defaultPreviewMaxRunes
	}
	runes := []rune(cleaned)
	if len(runes) <= maxRunes {
		return &cleaned
	}
	cut := maxRunes
	for cut > maxRunes/2 && !unicode.IsSpace(runes[cut]) {
		cut--
	}
	if cut <= maxRunes/2 {
		cut = maxRunes
	}
	out := strings.TrimRight(string(runes[:cut]), " ,;:-") + "…"
	return &out
}

var newsTimeLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"20060102T150405Z", // GDELT seendate
	time.RFC1123Z,
	time.RFC1123,
	time.RFC822Z,
	time.RFC822,
	"Mon, 2 Jan 2006 15:04:05 MST",
	"Mon, 2 Jan 2006 15:04:05 -0700",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

func parseFlexibleTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	for _, layout := range newsTimeLayouts {
		if t, err := time.Parse(layout, trimmed); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}
