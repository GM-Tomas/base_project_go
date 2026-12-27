package news

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
)

const defaultFinnhubBaseURL = "https://finnhub.io/api/v1"

// FinnhubClient consumes Finnhub company-news (for US/ADR tickers) and market-news (for crypto/general)
// when FINNHUB_API_KEY is configured (free tier: 60 req/min real-time).
type FinnhubClient struct {
	baseURL string
	apiKey  string
	client  *http.Client
	clock   func() time.Time
}

func NewFinnhubClient(client *http.Client, baseURL, apiKey string, clock func() time.Time) *FinnhubClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultFinnhubBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &FinnhubClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  strings.TrimSpace(apiKey),
		client:  client,
		clock:   clock,
	}
}

var _ outbound.NewsProvider = (*FinnhubClient)(nil)

func (c *FinnhubClient) Name() model.NewsProvider { return model.NewsProviderFinnhub }
func (c *FinnhubClient) Enabled() bool            { return c.apiKey != "" }

type finnhubItem struct {
	Headline string `json:"headline"`
	Source   string `json:"source"`
	URL      string `json:"url"`
	Summary  string `json:"summary"`
	Datetime int64  `json:"datetime"`
}

func (c *FinnhubClient) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	if !c.Enabled() {
		return nil, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = model.DefaultNewsLimit
	}
	now := c.clock().UTC()

	key, hasKey := resolveNewsInstrument(req)
	params := url.Values{}
	params.Set("token", c.apiKey)

	var endpoint string
	filterByQuery := ""
	switch {
	case hasKey && (key.Kind == model.AssetKindStock || key.Kind == model.AssetKindCEDEAR || key.Kind == model.AssetKindArgStock):
		params.Set("symbol", key.Symbol)
		params.Set("from", now.AddDate(0, 0, -14).Format("2006-01-02"))
		params.Set("to", now.Format("2006-01-02"))
		endpoint = c.baseURL + "/company-news?" + params.Encode()
	case hasKey && key.Kind == model.AssetKindCrypto:
		params.Set("category", "crypto")
		endpoint = c.baseURL + "/news?" + params.Encode()
		filterByQuery = strings.ToLower(strings.TrimSpace(req.Query))
	default:
		params.Set("category", "general")
		endpoint = c.baseURL + "/news?" + params.Encode()
		filterByQuery = strings.ToLower(strings.TrimSpace(req.Query))
	}

	body, err := doGet(ctx, c.client, model.NewsProviderFinnhub, endpoint, c.apiKey, now)
	if err != nil {
		return nil, err
	}

	var rows []finnhubItem
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, &ProviderError{
			Provider: model.NewsProviderFinnhub,
			Message:  "failed to decode Finnhub JSON response",
			Err:      err,
		}
	}

	articles := make([]model.NewsArticle, 0, len(rows))
	for _, item := range rows {
		title := strings.TrimSpace(item.Headline)
		link := strings.TrimSpace(item.URL)
		if title == "" || link == "" {
			continue
		}
		if filterByQuery != "" {
			hay := strings.ToLower(title + " " + item.Summary)
			if !strings.Contains(hay, filterByQuery) {
				if !hasKey || !strings.Contains(hay, strings.ToLower(key.Symbol)) {
					continue
				}
			}
		}
		pubAt := now
		if item.Datetime > 0 {
			pubAt = time.Unix(item.Datetime, 0).UTC()
		}
		src := strings.TrimSpace(item.Source)
		if src == "" {
			src = "Finnhub"
		}
		articles = append(articles, model.NewsArticle{
			Title:          title,
			SourceName:     src,
			URL:            link,
			PublishedAt:    pubAt,
			UpdatedAt:      nil,
			Provider:       model.NewsProviderFinnhub,
			ContentPreview: truncatePreview(item.Summary, defaultPreviewMaxRunes),
		})
	}

	sort.SliceStable(articles, func(i, j int) bool {
		return articles[i].PublishedAt.After(articles[j].PublishedAt)
	})
	if len(articles) > limit {
		articles = articles[:limit]
	}
	return articles, nil
}
