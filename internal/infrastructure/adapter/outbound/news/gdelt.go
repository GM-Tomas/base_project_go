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
	defaultGDELTBaseURL    = "https://api.gdeltproject.org/api/v2/doc/doc"
	defaultGDELTMaxRecords = 25
	maxGDELTMaxRecords     = 250
)

// GDELTClient consumes the GDELT DOC 2.0 API (artlist mode, keyless, updated every ~15 minutes).
type GDELTClient struct {
	baseURL string
	client  *http.Client
	clock   func() time.Time
}

func NewGDELTClient(client *http.Client, baseURL string, clock func() time.Time) *GDELTClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultGDELTBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &GDELTClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
		clock:   clock,
	}
}

var (
	_ outbound.NewsProvider          = (*GDELTClient)(nil)
	_ outbound.CombinedQueryProvider = (*GDELTClient)(nil)
)

func (c *GDELTClient) Name() model.NewsProvider {
	return model.NewsProviderGDELT
}

func (c *GDELTClient) Enabled() bool {
	return true
}

// CombineQueries merges multiple asset queries into a single GDELT OR expression so portfolio lookups
// consume only one upstream request instead of triggering GDELT's strict per-IP rate limit (HTTP 429).
func (c *GDELTClient) CombineQueries(queries []string) string {
	terms := make([]string, 0, len(queries))
	seen := make(map[string]bool, len(queries))
	for _, raw := range queries {
		for _, part := range strings.Split(raw, " OR ") {
			cleaned := sanitizeGDELTTerm(part)
			if cleaned == "" {
				continue
			}
			key := strings.ToLower(cleaned)
			if seen[key] {
				continue
			}
			seen[key] = true
			if strings.Contains(cleaned, " ") {
				terms = append(terms, `"`+cleaned+`"`)
			} else {
				terms = append(terms, cleaned)
			}
		}
	}
	switch len(terms) {
	case 0:
		return ""
	case 1:
		return terms[0]
	default:
		return "(" + strings.Join(terms, " OR ") + ")"
	}
}

func sanitizeGDELTTerm(raw string) string {
	replacer := strings.NewReplacer(`"`, "", "(", "", ")", "")
	return strings.Join(strings.Fields(replacer.Replace(strings.TrimSpace(raw))), " ")
}

type gdeltResponse struct {
	Articles []gdeltArticle `json:"articles"`
}

type gdeltArticle struct {
	URL           string `json:"url"`
	Title         string `json:"title"`
	SeenDate      string `json:"seendate"`
	Domain        string `json:"domain"`
	SourceCountry string `json:"sourcecountry"`
	Language      string `json:"language"`
}

func (c *GDELTClient) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, nil
	}
	maxRecords := req.Limit
	if maxRecords <= 0 {
		maxRecords = defaultGDELTMaxRecords
	}
	if maxRecords > maxGDELTMaxRecords {
		maxRecords = maxGDELTMaxRecords
	}

	params := url.Values{}
	params.Set("query", query)
	params.Set("mode", "artlist")
	params.Set("format", "json")
	params.Set("maxrecords", strconv.Itoa(maxRecords))
	endpoint := c.baseURL + "?" + params.Encode()

	now := c.clock().UTC()
	body, err := doGet(ctx, c.client, model.NewsProviderGDELT, endpoint, "", now)
	if err != nil {
		return nil, err
	}

	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" || trimmed == "{}" {
		return nil, nil
	}

	// GDELT sometimes returns HTTP 200 with a plain-text rate-limit or query error message instead of JSON.
	if !strings.HasPrefix(trimmed, "{") {
		lower := strings.ToLower(trimmed)
		rateLimited := strings.Contains(lower, "limit requests") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many")
		return nil, &ProviderError{
			Provider:    model.NewsProviderGDELT,
			RateLimited: rateLimited,
			Message:     truncateText(trimmed, 160),
		}
	}

	var payload gdeltResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &ProviderError{
			Provider: model.NewsProviderGDELT,
			Message:  "failed to decode GDELT JSON response",
			Err:      err,
		}
	}

	articles := make([]model.NewsArticle, 0, min(len(payload.Articles), maxRecords))
	for _, item := range payload.Articles {
		title := strings.TrimSpace(item.Title)
		link := strings.TrimSpace(item.URL)
		if title == "" || link == "" {
			continue
		}

		sourceName := strings.TrimSpace(item.Domain)
		if sourceName == "" {
			sourceName = hostFromURL(link)
		}

		pubAt, ok := parseFlexibleTime(item.SeenDate)
		if !ok {
			pubAt = now
		}

		articles = append(articles, model.NewsArticle{
			Title:          title,
			SourceName:     sourceName,
			URL:            link,
			PublishedAt:    pubAt,
			UpdatedAt:      nil,
			Provider:       model.NewsProviderGDELT,
			ContentPreview: nil,
		})
		if len(articles) >= maxRecords {
			break
		}
	}
	return articles, nil
}

func hostFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "gdelt"
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if host == "" {
		return "gdelt"
	}
	return host
}

func truncateText(s string, maxRunes int) string {
	runes := []rune(strings.Join(strings.Fields(s), " "))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	return string(runes[:maxRunes]) + "…"
}
