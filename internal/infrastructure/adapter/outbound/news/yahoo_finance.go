package news

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
)

const (
	defaultYahooNewsBaseURL = "https://feeds.finance.yahoo.com/rss/2.0/headline"
	yahooFinanceSourceName  = "Yahoo Finance"
)

// YahooFinanceClient consumes Yahoo Finance per-ticker RSS headline feeds without requiring an API key.
type YahooFinanceClient struct {
	baseURL string
	client  *http.Client
	clock   func() time.Time
}

func NewYahooFinanceClient(client *http.Client, baseURL string, clock func() time.Time) *YahooFinanceClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultYahooNewsBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &YahooFinanceClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
		clock:   clock,
	}
}

var _ outbound.NewsProvider = (*YahooFinanceClient)(nil)

func (c *YahooFinanceClient) Name() model.NewsProvider {
	return model.NewsProviderYahooFinance
}

func (c *YahooFinanceClient) Enabled() bool {
	return true
}

type yahooRSSFeed struct {
	Channel struct {
		Items []yahooRSSItem `xml:"item"`
	} `xml:"channel"`
}

type yahooRSSItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	PubDate     string `xml:"pubDate"`
	Description string `xml:"description"`
}

func (c *YahooFinanceClient) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	key, ok := resolveNewsInstrument(req)
	if !ok {
		return nil, nil
	}
	symbol, ok := yahooSymbol(key)
	if !ok {
		return nil, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = model.DefaultNewsLimit
	}

	params := url.Values{}
	params.Set("s", symbol)
	params.Set("region", "US")
	params.Set("lang", "en-US")
	endpoint := c.baseURL + "?" + params.Encode()

	now := c.clock().UTC()
	body, err := doGet(ctx, c.client, model.NewsProviderYahooFinance, endpoint, "", now)
	if err != nil {
		return nil, err
	}

	var feed yahooRSSFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, &ProviderError{
			Provider: model.NewsProviderYahooFinance,
			Message:  "failed to decode Yahoo Finance RSS feed",
			Err:      err,
		}
	}

	articles := make([]model.NewsArticle, 0, len(feed.Channel.Items))
	for _, item := range feed.Channel.Items {
		title := strings.TrimSpace(item.Title)
		link := strings.TrimSpace(item.Link)
		if title == "" || link == "" || isPlaceholderTitle(title) {
			continue
		}
		pubAt, ok := parseFlexibleTime(item.PubDate)
		if !ok {
			pubAt = now
		}
		articles = append(articles, model.NewsArticle{
			Title:          title,
			SourceName:     yahooFinanceSourceName,
			URL:            link,
			PublishedAt:    pubAt,
			UpdatedAt:      nil,
			Provider:       model.NewsProviderYahooFinance,
			ContentPreview: truncatePreview(item.Description, defaultPreviewMaxRunes),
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
