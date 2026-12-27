package news

import (
	"context"
	"encoding/xml"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
)

const (
	defaultGoogleNewsBaseURL = "https://news.google.com/rss/search"
	fallbackGoogleNewsSource = "Google News"
)

// GoogleNewsClient consumes Google News RSS search feeds without requiring an API key.
type GoogleNewsClient struct {
	baseURL string
	client  *http.Client
	clock   func() time.Time
}

func NewGoogleNewsClient(client *http.Client, baseURL string, clock func() time.Time) *GoogleNewsClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultGoogleNewsBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &GoogleNewsClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
		clock:   clock,
	}
}

var _ outbound.NewsProvider = (*GoogleNewsClient)(nil)

func (c *GoogleNewsClient) Name() model.NewsProvider {
	return model.NewsProviderGoogleNews
}

func (c *GoogleNewsClient) Enabled() bool {
	return true
}

type googleRSSFeed struct {
	Channel struct {
		Items []googleRSSItem `xml:"item"`
	} `xml:"channel"`
}

type googleRSSItem struct {
	Title       string          `xml:"title"`
	Link        string          `xml:"link"`
	PubDate     string          `xml:"pubDate"`
	Description string          `xml:"description"`
	Source      googleRSSSource `xml:"source"`
}

type googleRSSSource struct {
	Name string `xml:",chardata"`
	URL  string `xml:"url,attr"`
}

func (c *GoogleNewsClient) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, nil
	}
	limit := req.Limit
	if limit <= 0 {
		limit = model.DefaultNewsLimit
	}

	params := url.Values{}
	params.Set("q", query)
	endpoint := c.baseURL + "?" + params.Encode()

	now := c.clock().UTC()
	body, err := doGet(ctx, c.client, model.NewsProviderGoogleNews, endpoint, "", now)
	if err != nil {
		return nil, err
	}

	var feed googleRSSFeed
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, &ProviderError{
			Provider: model.NewsProviderGoogleNews,
			Message:  "failed to decode RSS XML feed",
			Err:      err,
		}
	}

	articles := make([]model.NewsArticle, 0, len(feed.Channel.Items))
	for _, item := range feed.Channel.Items {
		rawTitle := strings.TrimSpace(item.Title)
		link := strings.TrimSpace(item.Link)
		if rawTitle == "" || link == "" {
			continue
		}

		sourceName := strings.TrimSpace(item.Source.Name)
		title := stripGoogleNewsSourceSuffix(rawTitle, sourceName)
		if isPlaceholderTitle(title) {
			continue
		}
		if sourceName == "" {
			sourceName = fallbackGoogleNewsSource
		}

		pubAt, ok := parseFlexibleTime(item.PubDate)
		if !ok {
			pubAt = now
		}

		preview := googleNewsPreview(item.Description, title, sourceName)

		articles = append(articles, model.NewsArticle{
			Title:          title,
			SourceName:     sourceName,
			URL:            link,
			PublishedAt:    pubAt,
			UpdatedAt:      nil,
			Provider:       model.NewsProviderGoogleNews,
			ContentPreview: preview,
		})
	}

	// Google News RSS is not strictly ordered chronologically; sort newest-first before applying limit.
	sort.SliceStable(articles, func(i, j int) bool {
		return articles[i].PublishedAt.After(articles[j].PublishedAt)
	})
	if len(articles) > limit {
		articles = articles[:limit]
	}
	return articles, nil
}

// isPlaceholderTitle drops synthetic upstream placeholder tokens such as "META_TITLE_QUOTE".
func isPlaceholderTitle(title string) bool {
	if title == "" || strings.Contains(title, " ") || !strings.Contains(title, "_") {
		return false
	}
	for _, r := range title {
		if r != '_' && !unicode.IsUpper(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return len(title) >= 8
}

func stripGoogleNewsSourceSuffix(title, source string) string {
	if source == "" {
		return title
	}
	suffix := " - " + source
	if strings.HasSuffix(title, suffix) && len(title) > len(suffix) {
		return strings.TrimSpace(strings.TrimSuffix(title, suffix))
	}
	return title
}

// googleNewsPreview avoids returning boilerplate RSS descriptions that only repeat the headline and source.
func googleNewsPreview(rawDescription, title, source string) *string {
	cleaned := stripHTML(rawDescription)
	if cleaned == "" {
		return nil
	}
	normDesc := model.NormalizeNewsTitle(cleaned)
	normTitle := model.NormalizeNewsTitle(title)
	normCombined := model.NormalizeNewsTitle(title + " " + source)
	if normDesc == "" || normDesc == normTitle || normDesc == normCombined {
		return nil
	}
	return truncatePreview(cleaned, defaultPreviewMaxRunes)
}
