package news_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/outbound/news"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGoogleNewsClient_FetchNews(t *testing.T) {
	now := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	rss := `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
  <item>
    <title>META_TITLE_QUOTE - Yahoo Finance</title>
    <link>https://example.com/placeholder</link>
    <pubDate>Sat, 26 Dec 2026 23:55:00 GMT</pubDate>
    <source url="https://finance.yahoo.com">Yahoo Finance</source>
  </item>
  <item>
    <title>Bitcoin rallies past 100k - CoinDesk</title>
    <link>https://news.google.com/rss/articles/btc1?oc=5</link>
    <pubDate>Sat, 26 Dec 2026 23:30:00 GMT</pubDate>
    <description><![CDATA[<a href="https://example.com">Bitcoin rallies past 100k</a> <font color="#6f6f6f">CoinDesk</font>]]></description>
    <source url="https://www.coindesk.com">CoinDesk</source>
  </item>
  <item>
    <title>Ethereum upgrades staking rewards</title>
    <link>https://example.com/eth-upgrade</link>
    <pubDate>not-a-valid-date</pubDate>
    <description><![CDATA[<p>Validators see &amp; improved <b>yield</b> after protocol upgrade.</p>]]></description>
  </item>
  <item>
    <title></title>
    <link>https://example.com/skip-empty</link>
  </item>
</channel></rss>`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bitcoin", r.URL.Query().Get("q"))
		w.Header().Set("Content-Type", "application/rss+xml")
		_, _ = w.Write([]byte(rss))
	}))
	defer srv.Close()

	client := news.NewGoogleNewsClient(srv.Client(), srv.URL, func() time.Time { return now })
	assert.Equal(t, model.NewsProviderGoogleNews, client.Name())
	assert.True(t, client.Enabled())

	items, err := client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Bitcoin", Limit: 10})
	require.NoError(t, err)
	require.Len(t, items, 2) // empty title + META_TITLE_QUOTE dropped

	// Sorted newest-first: fallback now (Dec 27 01:00) before CoinDesk (Dec 26 23:30)
	assert.Equal(t, "Google News", items[0].SourceName)
	assert.Equal(t, now, items[0].PublishedAt)
	require.NotNil(t, items[0].ContentPreview)
	assert.Equal(t, "Validators see & improved yield after protocol upgrade.", *items[0].ContentPreview)

	assert.Equal(t, "Bitcoin rallies past 100k", items[1].Title)
	assert.Equal(t, "CoinDesk", items[1].SourceName)
	assert.Equal(t, "https://news.google.com/rss/articles/btc1?oc=5", items[1].URL)
	assert.Equal(t, time.Date(2026, 12, 26, 23, 30, 0, 0, time.UTC), items[1].PublishedAt)
	assert.Nil(t, items[1].UpdatedAt)
	assert.Equal(t, model.NewsProviderGoogleNews, items[1].Provider)
	assert.Nil(t, items[1].ContentPreview) // boilerplate duplicate description suppressed

	// Verify limit is applied AFTER newest-first sorting
	topOne, err := client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Bitcoin", Limit: 1})
	require.NoError(t, err)
	require.Len(t, topOne, 1)
	assert.Equal(t, now, topOne[0].PublishedAt)
}

func TestGoogleNewsClient_ErrorsAndTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "badxml" {
			_, _ = w.Write([]byte("<not-rss"))
			return
		}
		if r.URL.Query().Get("q") == "slow" {
			time.Sleep(150 * time.Millisecond)
			_, _ = w.Write([]byte("<rss/>"))
			return
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer srv.Close()

	client := news.NewGoogleNewsClient(srv.Client(), srv.URL, nil)
	_, err := client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "badxml"})
	assert.Error(t, err)

	_, err = client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "status"})
	assert.Error(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err = client.FetchNews(ctx, outbound.NewsFetchRequest{Query: "slow"})
	assert.Error(t, err)
}

func TestGDELTClient_FetchNewsAndRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "artlist", r.URL.Query().Get("mode"))
		assert.Equal(t, "json", r.URL.Query().Get("format"))
		switch r.URL.Query().Get("query") {
		case "rate429":
			w.Header().Set("Retry-After", "45")
			w.WriteHeader(http.StatusTooManyRequests)
		case "ratetext":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("Please limit requests to one every 5 seconds."))
		case "empty":
			_, _ = w.Write([]byte("{}"))
		default:
			assert.Equal(t, "25", r.URL.Query().Get("maxrecords"))
			_, _ = w.Write([]byte(`{
				"articles": [
					{
						"url": "https://www.reuters.com/markets/btc",
						"title": "Bitcoin holds near highs",
						"seendate": "20261226T221500Z",
						"domain": "reuters.com"
					},
					{
						"url": "https://www.bloomberg.com/news/eth",
						"title": "Ethereum volume rises",
						"seendate": "20261226T200000Z"
					}
				]
			}`))
		}
	}))
	defer srv.Close()

	client := news.NewGDELTClient(srv.Client(), srv.URL, func() time.Time { return now })
	assert.Equal(t, model.NewsProviderGDELT, client.Name())
	assert.True(t, client.Enabled())
	assert.Equal(t, `(Bitcoin OR "Argentine peso")`, client.CombineQueries([]string{"Bitcoin", ` "Argentine (peso)" `}))
	assert.Equal(t, `(Bitcoin OR "bonos argentinos" OR AE38)`, client.CombineQueries([]string{"Bitcoin", "bonos argentinos OR AE38", "ae38"}))
	assert.Equal(t, "Bitcoin", client.CombineQueries([]string{"Bitcoin"}))

	items, err := client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Bitcoin", Limit: 25})
	require.NoError(t, err)
	require.Len(t, items, 2)
	assert.Equal(t, "reuters.com", items[0].SourceName)
	assert.Equal(t, time.Date(2026, 12, 26, 22, 15, 0, 0, time.UTC), items[0].PublishedAt)
	assert.Nil(t, items[0].UpdatedAt)
	assert.Nil(t, items[0].ContentPreview)
	assert.Equal(t, "bloomberg.com", items[1].SourceName)

	empty, err := client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "empty"})
	require.NoError(t, err)
	assert.Empty(t, empty)

	_, err = client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "rate429"})
	require.Error(t, err)
	assert.True(t, news.IsRateLimited(err))
	assert.Equal(t, 45*time.Second, news.RetryAfterDuration(err))

	_, err = client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "ratetext"})
	require.Error(t, err)
	assert.True(t, news.IsRateLimited(err))
}

func TestGuardianClient_DisabledAndEnabled(t *testing.T) {
	disabled := news.NewGuardianClient(nil, "", "", nil)
	assert.Equal(t, model.NewsProviderGuardian, disabled.Name())
	assert.False(t, disabled.Enabled())
	items, err := disabled.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Bitcoin"})
	require.NoError(t, err)
	assert.Nil(t, items)

	secret := "super-secret-guardian-key-999"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "bodyText,lastModified", r.URL.Query().Get("show-fields"))
		assert.Equal(t, secret, r.URL.Query().Get("api-key"))
		if r.URL.Query().Get("q") == "fail" {
			_, _ = w.Write([]byte(`{"response":{"status":"error","message":"bad key `+secret+`"}}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"response": {
				"status": "ok",
				"results": [
					{
						"webTitle": "Argentina bonds rally after fiscal surplus",
						"webUrl": "https://www.theguardian.com/world/argentina-bonds",
						"webPublicationDate": "2026-12-26T23:00:00Z",
						"fields": {
							"bodyText": "` + strings.Repeat("Bond markets reacted positively today. ", 12) + `",
							"lastModified": "2026-12-26T23:45:00Z"
						}
					}
				]
			}
		}`))
	}))
	defer srv.Close()

	client := news.NewGuardianClient(srv.Client(), srv.URL, secret, nil)
	assert.True(t, client.Enabled())

	items, err = client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Argentina", Limit: 10})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, "The Guardian", items[0].SourceName)
	assert.Equal(t, model.NewsProviderGuardian, items[0].Provider)
	require.NotNil(t, items[0].UpdatedAt)
	assert.Equal(t, time.Date(2026, 12, 26, 23, 45, 0, 0, time.UTC), *items[0].UpdatedAt)
	require.NotNil(t, items[0].ContentPreview)
	assert.True(t, strings.HasSuffix(*items[0].ContentPreview, "…"))
	assert.LessOrEqual(t, len([]rune(*items[0].ContentPreview)), 281)

	_, err = client.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "fail"})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secret)
	assert.Contains(t, err.Error(), "[REDACTED]")
}

func TestNewDefaultProviders(t *testing.T) {
	provs := news.NewDefaultProviders(news.DefaultConfig{})
	require.Len(t, provs, 10)
	enabledByDefault := map[model.NewsProvider]bool{
		model.NewsProviderGoogleNews:   true,
		model.NewsProviderGoogleNewsAR: true,
		model.NewsProviderYahooFinance: true,
		model.NewsProviderGDELT:        true,
	}
	for _, p := range provs {
		assert.Equal(t, enabledByDefault[p.Name()], p.Enabled(), string(p.Name()))
	}

	withKeys := news.NewDefaultProviders(news.DefaultConfig{
		GuardianAPIKey:     "g",
		FinnhubAPIKey:      "f",
		MarketauxAPIKey:    "m",
		AlphaVantageAPIKey: "a",
		GNewsAPIKey:        "n",
		AlpacaAPIKey:       "ak",
		AlpacaAPISecret:    "as",
	})
	for _, p := range withKeys {
		assert.True(t, p.Enabled(), string(p.Name()))
	}
}
