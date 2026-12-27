package dto

import "time"

// NewsArticleDTO matches the normalized news article JSON contract:
// title, source_name, url, published_at (ISO 8601 UTC), updated_at (ISO 8601 UTC | null),
// provider ("google_news" | "gdelt" | "guardian"), content_preview (string | null).
type NewsArticleDTO struct {
	Title          string  `json:"title"`
	SourceName     string  `json:"source_name"`
	URL            string  `json:"url"`
	PublishedAt    string  `json:"published_at"`
	UpdatedAt      *string `json:"updated_at"`
	Provider       string  `json:"provider"`
	ContentPreview *string `json:"content_preview"`
}

// NewsProviderStatusDTO reports the outcome of one upstream news provider for observability.
type NewsProviderStatusDTO struct {
	Provider string `json:"provider"`
	Status   string `json:"status"`
	Count    int    `json:"count"`
	Error    string `json:"error,omitempty"`
}

// AssetNewsQueryDTO identifies a query derived from a user's holding or explicit search parameter.
type AssetNewsQueryDTO struct {
	Query         string `json:"query"`
	HoldingName   string `json:"holding_name,omitempty"`
	InstrumentKey string `json:"instrument_key,omitempty"`
}

// NewsResponse is returned by GET /api/v1/news and GET /api/v1/news/portfolio.
type NewsResponse struct {
	Articles  []NewsArticleDTO        `json:"articles"`
	Queries   []AssetNewsQueryDTO     `json:"queries"`
	Providers []NewsProviderStatusDTO `json:"providers"`
	FetchedAt time.Time               `json:"fetched_at"`
}
