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
	defaultGNewsBaseURL = "https://gnews.io/api/v4/search"
	maxGNewsFreeLimit   = 10
)

// GNewsClient consumes GNews.io search API when GNEWS_API_KEY is configured.
type GNewsClient struct {
	baseURL string
	apiKey  string
	client  *http.Client
	clock   func() time.Time
}

func NewGNewsClient(client *http.Client, baseURL, apiKey string, clock func() time.Time) *GNewsClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultGNewsBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &GNewsClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  strings.TrimSpace(apiKey),
		client:  client,
		clock:   clock,
	}
}

var _ outbound.NewsProvider = (*GNewsClient)(nil)

func (c *GNewsClient) Name() model.NewsProvider { return model.NewsProviderGNews }
func (c *GNewsClient) Enabled() bool            { return c.apiKey != "" }

type gnewsResponse struct {
	Articles []gnewsItem `json:"articles"`
}

type gnewsItem struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
	PublishedAt string `json:"publishedAt"`
	Source      struct {
		Name string `json:"name"`
	} `json:"source"`
}

func (c *GNewsClient) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	if !c.Enabled() {
		return nil, nil
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, nil
	}
	maxItems := req.Limit
	if maxItems <= 0 {
		maxItems = maxGNewsFreeLimit
	}
	if maxItems > maxGNewsFreeLimit {
		maxItems = maxGNewsFreeLimit
	}

	params := url.Values{}
	params.Set("q", query)
	params.Set("max", strconv.Itoa(maxItems))
	params.Set("apikey", c.apiKey)
	endpoint := c.baseURL + "?" + params.Encode()

	now := c.clock().UTC()
	body, err := doGet(ctx, c.client, model.NewsProviderGNews, endpoint, c.apiKey, now)
	if err != nil {
		return nil, err
	}

	var payload gnewsResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &ProviderError{
			Provider: model.NewsProviderGNews,
			Message:  "failed to decode GNews JSON response",
			Err:      err,
		}
	}

	articles := make([]model.NewsArticle, 0, min(len(payload.Articles), maxItems))
	for _, item := range payload.Articles {
		title := strings.TrimSpace(item.Title)
		link := strings.TrimSpace(item.URL)
		if title == "" || link == "" {
			continue
		}
		pubAt, ok := parseFlexibleTime(item.PublishedAt)
		if !ok {
			pubAt = now
		}
		src := strings.TrimSpace(item.Source.Name)
		if src == "" {
			src = hostFromURL(link)
		}
		articles = append(articles, model.NewsArticle{
			Title:          title,
			SourceName:     src,
			URL:            link,
			PublishedAt:    pubAt,
			UpdatedAt:      nil,
			Provider:       model.NewsProviderGNews,
			ContentPreview: truncatePreview(item.Description, defaultPreviewMaxRunes),
		})
		if len(articles) >= maxItems {
			break
		}
	}
	return articles, nil
}
