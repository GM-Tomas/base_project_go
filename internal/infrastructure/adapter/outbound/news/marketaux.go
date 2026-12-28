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
	defaultMarketauxBaseURL = "https://api.marketaux.com/v1/news/all"
	maxMarketauxLimit       = 50
)

// MarketauxClient consumes Marketaux financial news when MARKETAUX_API_KEY is configured.
type MarketauxClient struct {
	baseURL string
	apiKey  string
	client  *http.Client
	clock   func() time.Time
}

func NewMarketauxClient(client *http.Client, baseURL, apiKey string, clock func() time.Time) *MarketauxClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultMarketauxBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &MarketauxClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  strings.TrimSpace(apiKey),
		client:  client,
		clock:   clock,
	}
}

var _ outbound.NewsProvider = (*MarketauxClient)(nil)

func (c *MarketauxClient) Name() model.NewsProvider { return model.NewsProviderMarketaux }
func (c *MarketauxClient) Enabled() bool            { return c.apiKey != "" }

type marketauxEnvelope struct {
	Data []marketauxItem `json:"data"`
}

type marketauxItem struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Snippet     string `json:"snippet"`
	URL         string `json:"url"`
	PublishedAt string `json:"published_at"`
	Source      string `json:"source"`
}

func (c *MarketauxClient) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	if !c.Enabled() {
		return nil, nil
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = model.DefaultNewsLimit
	}
	if limit > maxMarketauxLimit {
		limit = maxMarketauxLimit
	}

	params := url.Values{}
	params.Set("api_token", c.apiKey)
	params.Set("limit", strconv.Itoa(limit))
	if key, ok := resolveNewsInstrument(req); ok && (key.Kind == model.AssetKindStock || key.Kind == model.AssetKindCEDEAR || key.Kind == model.AssetKindArgStock) {
		params.Set("symbols", key.Symbol)
		params.Set("filter_entities", "true")
	} else {
		params.Set("search", query)
	}
	endpoint := c.baseURL + "?" + params.Encode()

	now := c.clock().UTC()
	body, err := doGet(ctx, c.client, model.NewsProviderMarketaux, endpoint, c.apiKey, now)
	if err != nil {
		return nil, err
	}

	var payload marketauxEnvelope
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &ProviderError{
			Provider: model.NewsProviderMarketaux,
			Message:  "failed to decode Marketaux JSON response",
			Err:      err,
		}
	}

	articles := make([]model.NewsArticle, 0, min(len(payload.Data), limit))
	for _, item := range payload.Data {
		title := strings.TrimSpace(item.Title)
		link := strings.TrimSpace(item.URL)
		if title == "" || link == "" {
			continue
		}
		pubAt, ok := parseFlexibleTime(item.PublishedAt)
		if !ok {
			pubAt = now
		}
		src := strings.TrimSpace(item.Source)
		if src == "" {
			src = hostFromURL(link)
		}
		rawPreview := item.Description
		if strings.TrimSpace(rawPreview) == "" {
			rawPreview = item.Snippet
		}
		articles = append(articles, model.NewsArticle{
			Title:          title,
			SourceName:     src,
			URL:            link,
			PublishedAt:    pubAt,
			UpdatedAt:      nil,
			Provider:       model.NewsProviderMarketaux,
			ContentPreview: truncatePreview(rawPreview, defaultPreviewMaxRunes),
		})
		if len(articles) >= limit {
			break
		}
	}
	return articles, nil
}
