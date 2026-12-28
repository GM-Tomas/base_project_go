package outbound

import (
	"context"
	"errors"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
)

// NewsFetchRequest describes a single search request sent to an upstream news provider.
type NewsFetchRequest struct {
	Query         string
	InstrumentKey string // optional KIND:TICKER (e.g. CEDEAR:AAPL, CRYPTO:BTC) for ticker-based providers
	Limit         int
}

// NewsProvider fetches normalized news articles from a single free news source.
// Implementations must respect ctx cancellation/timeouts and avoid leaking credentials in errors.
type NewsProvider interface {
	Name() model.NewsProvider
	// Enabled reports whether this provider is configured to execute requests (e.g., optional API key present).
	Enabled() bool
	FetchNews(ctx context.Context, req NewsFetchRequest) ([]model.NewsArticle, error)
}

// CombinedQueryProvider is optionally implemented by providers with strict rate limits (e.g., GDELT)
// that prefer receiving multiple asset terms combined into a single OR query per portfolio request.
type CombinedQueryProvider interface {
	CombineQueries(queries []string) string
}

// RateLimitedError may be implemented by provider errors to signal HTTP 429 / upstream rate limiting.
type RateLimitedError interface {
	error
	IsRateLimited() bool
	RetryAfterDuration() time.Duration
}

// RateLimitInfo reports whether err represents a rate-limit rejection and its optional Retry-After duration.
func RateLimitInfo(err error) (time.Duration, bool) {
	var rle RateLimitedError
	if errors.As(err, &rle) && rle.IsRateLimited() {
		return rle.RetryAfterDuration(), true
	}
	return 0, false
}
