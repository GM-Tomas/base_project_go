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
	defaultAlpacaNewsBaseURL = "https://data.alpaca.markets/v1beta1/news"
	maxAlpacaNewsLimit       = 50
)

// AlpacaNewsClient consumes Alpaca's market news API (Benzinga feed) by reusing the existing
// ALPACA_API_KEY and ALPACA_API_SECRET environment variables.
type AlpacaNewsClient struct {
	baseURL   string
	apiKey    string
	apiSecret string
	client    *http.Client
	clock     func() time.Time
}

func NewAlpacaNewsClient(client *http.Client, baseURL, apiKey, apiSecret string, clock func() time.Time) *AlpacaNewsClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultAlpacaNewsBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &AlpacaNewsClient{
		baseURL:   strings.TrimRight(baseURL, "/"),
		apiKey:    strings.TrimSpace(apiKey),
		apiSecret: strings.TrimSpace(apiSecret),
		client:    client,
		clock:     clock,
	}
}

var _ outbound.NewsProvider = (*AlpacaNewsClient)(nil)

func (c *AlpacaNewsClient) Name() model.NewsProvider { return model.NewsProviderAlpaca }
func (c *AlpacaNewsClient) Enabled() bool            { return c.apiKey != "" && c.apiSecret != "" }

type alpacaNewsEnvelope struct {
	News []alpacaNewsItem `json:"news"`
}

type alpacaNewsItem struct {
	Headline  string `json:"headline"`
	Summary   string `json:"summary"`
	Source    string `json:"source"`
	URL       string `json:"url"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

func (c *AlpacaNewsClient) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	if !c.Enabled() {
		return nil, nil
	}
	key, ok := resolveNewsInstrument(req)
	if !ok {
		return nil, nil
	}
	var symbol string
	switch key.Kind {
	case model.AssetKindCrypto:
		symbol = key.Symbol + "USD"
	case model.AssetKindStock, model.AssetKindCEDEAR, model.AssetKindArgStock:
		symbol = key.Symbol
	default:
		return nil, nil
	}

	limit := req.Limit
	if limit <= 0 {
		limit = model.DefaultNewsLimit
	}
	if limit > maxAlpacaNewsLimit {
		limit = maxAlpacaNewsLimit
	}

	params := url.Values{}
	params.Set("symbols", symbol)
	params.Set("limit", strconv.Itoa(limit))
	params.Set("sort", "desc")
	endpoint := c.baseURL + "?" + params.Encode()

	now := c.clock().UTC()
	headers := map[string]string{
		"APCA-API-KEY-ID":     c.apiKey,
		"APCA-API-SECRET-KEY": c.apiSecret,
	}
	body, err := doGetWithHeaders(ctx, c.client, model.NewsProviderAlpaca, endpoint, headers, now, c.apiKey, c.apiSecret)
	if err != nil {
		return nil, err
	}

	var payload alpacaNewsEnvelope
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &ProviderError{
			Provider: model.NewsProviderAlpaca,
			Message:  "failed to decode Alpaca News JSON response",
			Err:      err,
		}
	}

	articles := make([]model.NewsArticle, 0, min(len(payload.News), limit))
	for _, item := range payload.News {
		title := strings.TrimSpace(item.Headline)
		link := strings.TrimSpace(item.URL)
		if title == "" || link == "" {
			continue
		}
		pubAt, ok := parseFlexibleTime(item.CreatedAt)
		if !ok {
			pubAt = now
		}
		var updatedAt *time.Time
		if u, ok := parseFlexibleTime(item.UpdatedAt); ok {
			updatedAt = &u
		}
		src := strings.TrimSpace(item.Source)
		if src == "" {
			src = "Alpaca"
		}
		articles = append(articles, model.NewsArticle{
			Title:          title,
			SourceName:     src,
			URL:            link,
			PublishedAt:    pubAt,
			UpdatedAt:      updatedAt,
			Provider:       model.NewsProviderAlpaca,
			ContentPreview: truncatePreview(item.Summary, defaultPreviewMaxRunes),
		})
		if len(articles) >= limit {
			break
		}
	}
	return articles, nil
}
