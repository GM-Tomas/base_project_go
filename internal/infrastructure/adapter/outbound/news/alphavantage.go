package news

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
)

const (
	defaultAlphaVantageBaseURL = "https://www.alphavantage.co/query"
	maxAlphaVantageLimit       = 50
)

// AlphaVantageClient consumes Alpha Vantage NEWS_SENTIMENT when ALPHA_VANTAGE_API_KEY is configured.
type AlphaVantageClient struct {
	baseURL string
	apiKey  string
	client  *http.Client
	clock   func() time.Time
}

func NewAlphaVantageClient(client *http.Client, baseURL, apiKey string, clock func() time.Time) *AlphaVantageClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultAlphaVantageBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &AlphaVantageClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  strings.TrimSpace(apiKey),
		client:  client,
		clock:   clock,
	}
}

var _ outbound.NewsProvider = (*AlphaVantageClient)(nil)

func (c *AlphaVantageClient) Name() model.NewsProvider { return model.NewsProviderAlphaVantage }
func (c *AlphaVantageClient) Enabled() bool            { return c.apiKey != "" }

type alphaVantageResponse struct {
	Feed        []alphaVantageItem `json:"feed"`
	Note        string             `json:"Note"`
	Information string             `json:"Information"`
}

type alphaVantageItem struct {
	Title         string `json:"title"`
	URL           string `json:"url"`
	TimePublished string `json:"time_published"`
	Summary       string `json:"summary"`
	Source        string `json:"source"`
}

func (c *AlphaVantageClient) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	if !c.Enabled() {
		return nil, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = model.DefaultNewsLimit
	}
	if limit > maxAlphaVantageLimit {
		limit = maxAlphaVantageLimit
	}

	params := url.Values{}
	params.Set("function", "NEWS_SENTIMENT")
	params.Set("sort", "LATEST")
	params.Set("limit", strconv.Itoa(limit))
	params.Set("apikey", c.apiKey)

	if key, ok := resolveNewsInstrument(req); ok {
		switch key.Kind {
		case model.AssetKindCrypto:
			params.Set("tickers", "CRYPTO:"+key.Symbol)
		case model.AssetKindStock, model.AssetKindCEDEAR, model.AssetKindArgStock:
			params.Set("tickers", key.Symbol)
		default:
			params.Set("topics", "economy_macro")
		}
	} else {
		params.Set("topics", "financial_markets")
	}
	endpoint := c.baseURL + "?" + params.Encode()

	now := c.clock().UTC()
	body, err := doGet(ctx, c.client, model.NewsProviderAlphaVantage, endpoint, c.apiKey, now)
	if err != nil {
		return nil, err
	}

	var payload alphaVantageResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &ProviderError{
			Provider: model.NewsProviderAlphaVantage,
			Message:  "failed to decode Alpha Vantage JSON response",
			Err:      err,
		}
	}
	if len(payload.Feed) == 0 && (payload.Note != "" || payload.Information != "") {
		msg := payload.Note
		if msg == "" {
			msg = payload.Information
		}
		lower := strings.ToLower(msg)
		return nil, &ProviderError{
			Provider:    model.NewsProviderAlphaVantage,
			RateLimited: strings.Contains(lower, "rate limit") || strings.Contains(lower, "25 requests"),
			Message:     sanitizeErrorMessage(msg, c.apiKey),
		}
	}

	articles := make([]model.NewsArticle, 0, min(len(payload.Feed), limit))
	for _, item := range payload.Feed {
		title := strings.TrimSpace(item.Title)
		link := strings.TrimSpace(item.URL)
		if title == "" || link == "" {
			continue
		}
		pubAt, ok := parseAlphaVantageTime(item.TimePublished)
		if !ok {
			pubAt = now
		}
		src := strings.TrimSpace(item.Source)
		if src == "" {
			src = "Alpha Vantage"
		}
		articles = append(articles, model.NewsArticle{
			Title:          title,
			SourceName:     src,
			URL:            link,
			PublishedAt:    pubAt,
			UpdatedAt:      nil,
			Provider:       model.NewsProviderAlphaVantage,
			ContentPreview: truncatePreview(item.Summary, defaultPreviewMaxRunes),
		})
		if len(articles) >= limit {
			break
		}
	}
	return articles, nil
}

func parseAlphaVantageTime(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if t, err := time.Parse("20060102T150405", trimmed); err == nil {
		return t.UTC(), true
	}
	return parseFlexibleTime(trimmed)
}
