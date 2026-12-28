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
	defaultGuardianBaseURL     = "https://content.guardianapis.com/search"
	guardianSourceName         = "The Guardian"
	maxGuardianPageSize        = 50
)

// GuardianClient consumes The Guardian Open Platform search API when GUARDIAN_API_KEY is configured.
type GuardianClient struct {
	baseURL string
	apiKey  string
	client  *http.Client
	clock   func() time.Time
}

func NewGuardianClient(client *http.Client, baseURL, apiKey string, clock func() time.Time) *GuardianClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultGuardianBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &GuardianClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  strings.TrimSpace(apiKey),
		client:  client,
		clock:   clock,
	}
}

var _ outbound.NewsProvider = (*GuardianClient)(nil)

func (c *GuardianClient) Name() model.NewsProvider {
	return model.NewsProviderGuardian
}

func (c *GuardianClient) Enabled() bool {
	return c.apiKey != ""
}

type guardianEnvelope struct {
	Response struct {
		Status  string           `json:"status"`
		Message string           `json:"message"`
		Results []guardianResult `json:"results"`
	} `json:"response"`
}

type guardianResult struct {
	WebTitle           string          `json:"webTitle"`
	WebURL             string          `json:"webUrl"`
	WebPublicationDate string          `json:"webPublicationDate"`
	Fields             *guardianFields `json:"fields"`
}

type guardianFields struct {
	BodyText     string `json:"bodyText"`
	LastModified string `json:"lastModified"`
}

func (c *GuardianClient) FetchNews(ctx context.Context, req outbound.NewsFetchRequest) ([]model.NewsArticle, error) {
	if !c.Enabled() {
		return nil, nil
	}
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, nil
	}
	pageSize := req.Limit
	if pageSize <= 0 {
		pageSize = model.DefaultNewsLimit
	}
	if pageSize > maxGuardianPageSize {
		pageSize = maxGuardianPageSize
	}

	params := url.Values{}
	params.Set("q", query)
	params.Set("show-fields", "bodyText,lastModified")
	params.Set("page-size", strconv.Itoa(pageSize))
	params.Set("order-by", "newest")
	params.Set("api-key", c.apiKey)
	endpoint := c.baseURL + "?" + params.Encode()

	now := c.clock().UTC()
	body, err := doGet(ctx, c.client, model.NewsProviderGuardian, endpoint, c.apiKey, now)
	if err != nil {
		return nil, err
	}

	var payload guardianEnvelope
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, &ProviderError{
			Provider: model.NewsProviderGuardian,
			Message:  "failed to decode Guardian JSON response",
			Err:      err,
		}
	}
	if payload.Response.Status != "" && !strings.EqualFold(payload.Response.Status, "ok") {
		msg := sanitizeErrorMessage(payload.Response.Message, c.apiKey)
		if msg == "" {
			msg = "Guardian returned status " + payload.Response.Status
		}
		return nil, &ProviderError{
			Provider: model.NewsProviderGuardian,
			Message:  msg,
		}
	}

	articles := make([]model.NewsArticle, 0, min(len(payload.Response.Results), pageSize))
	for _, item := range payload.Response.Results {
		title := strings.TrimSpace(item.WebTitle)
		link := strings.TrimSpace(item.WebURL)
		if title == "" || link == "" {
			continue
		}

		pubAt, ok := parseFlexibleTime(item.WebPublicationDate)
		if !ok {
			pubAt = now
		}

		var (
			updatedAt *time.Time
			preview   *string
		)
		if item.Fields != nil {
			if u, ok := parseFlexibleTime(item.Fields.LastModified); ok {
				updatedAt = &u
			}
			preview = truncatePreview(item.Fields.BodyText, defaultPreviewMaxRunes)
		}

		articles = append(articles, model.NewsArticle{
			Title:          title,
			SourceName:     guardianSourceName,
			URL:            link,
			PublishedAt:    pubAt,
			UpdatedAt:      updatedAt,
			Provider:       model.NewsProviderGuardian,
			ContentPreview: preview,
		})
		if len(articles) >= pageSize {
			break
		}
	}
	return articles, nil
}
