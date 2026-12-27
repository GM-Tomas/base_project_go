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

func TestGoogleNewsARClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "es-419", r.URL.Query().Get("hl"))
		assert.Equal(t, "AR", r.URL.Query().Get("gl"))
		assert.Equal(t, "AR:es-419", r.URL.Query().Get("ceid"))
		assert.Equal(t, "bonos argentinos", r.URL.Query().Get("q"))
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
  <item>
    <title>Bonos argentinos suben en la apertura - Infobae</title>
    <link>https://news.google.com/rss/articles/ar1</link>
    <pubDate>Sun, 27 Dec 2026 12:00:00 GMT</pubDate>
    <source url="https://www.infobae.com">Infobae</source>
  </item>
</channel></rss>`))
	}))
	defer srv.Close()

	// Test localized query from InstrumentKey
	ar := news.NewGoogleNewsARClient(srv.Client(), srv.URL, nil)
	assert.Equal(t, model.NewsProviderGoogleNewsAR, ar.Name())
	assert.True(t, ar.Enabled())

	items, err := ar.FetchNews(context.Background(), outbound.NewsFetchRequest{
		Query:         "Argentina sovereign bonds",
		InstrumentKey: "ARG_BOND:AE38",
		Limit:         5,
	})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, model.NewsProviderGoogleNewsAR, items[0].Provider)
	assert.Equal(t, "Infobae", items[0].SourceName)
}

func TestYahooFinanceClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "BTC-USD", r.URL.Query().Get("s"))
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0"><channel>
  <item>
    <title>Bitcoin rallies late Sunday</title>
    <link>https://finance.yahoo.com/news/btc-rallies</link>
    <pubDate>Sun, 27 Dec 2026 14:00:00 +0000</pubDate>
    <description>Crypto markets moved higher.</description>
  </item>
</channel></rss>`))
	}))
	defer srv.Close()

	client := news.NewYahooFinanceClient(srv.Client(), srv.URL, nil)
	assert.Equal(t, model.NewsProviderYahooFinance, client.Name())
	assert.True(t, client.Enabled())

	items, err := client.FetchNews(context.Background(), outbound.NewsFetchRequest{
		Query:         "Bitcoin",
		InstrumentKey: "CRYPTO:BTC",
		Limit:         5,
	})
	require.NoError(t, err)
	require.Len(t, items, 1)
	assert.Equal(t, model.NewsProviderYahooFinance, items[0].Provider)
	assert.Equal(t, "Yahoo Finance", items[0].SourceName)
	require.NotNil(t, items[0].ContentPreview)
}

func TestOptionalAPIKeyNewsClients(t *testing.T) {
	now := time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	secret := "secret-token-xyz"
	secret2 := "secret-pass-abc"

	// 1. Finnhub (stock company-news + crypto market-news)
	fhSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, secret, r.URL.Query().Get("token"))
		if strings.HasSuffix(r.URL.Path, "/company-news") {
			assert.Equal(t, "AAPL", r.URL.Query().Get("symbol"))
			_, _ = w.Write([]byte(`[{"headline":"Apple hits high","source":"Reuters","url":"https://reuters.com/aapl","summary":"Strong quarter.","datetime":1798380000}]`))
			return
		}
		_, _ = w.Write([]byte(`[{"headline":"Bitcoin climbs","source":"CoinDesk","url":"https://coindesk.com/btc","summary":"BTC rises.","datetime":1798380000},{"headline":"Unrelated dog coin","source":"Blog","url":"https://blog.test/dog","summary":"Nope.","datetime":1798380000}]`))
	}))
	defer fhSrv.Close()
	fh := news.NewFinnhubClient(fhSrv.Client(), fhSrv.URL, secret, clock)
	fhItems, err := fh.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Apple stock", InstrumentKey: "CEDEAR:AAPL", Limit: 5})
	require.NoError(t, err)
	require.Len(t, fhItems, 1)
	assert.Equal(t, model.NewsProviderFinnhub, fhItems[0].Provider)
	fhCrypto, err := fh.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Bitcoin", InstrumentKey: "CRYPTO:BTC", Limit: 5})
	require.NoError(t, err)
	require.Len(t, fhCrypto, 1)

	// 2. Marketaux
	mxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, secret, r.URL.Query().Get("api_token"))
		assert.Equal(t, "NVDA", r.URL.Query().Get("symbols"))
		_, _ = w.Write([]byte(`{"data":[{"title":"NVIDIA expands AI chips","description":"Guidance raised.","url":"https://example.com/nvda","published_at":"2026-12-27T14:00:00Z","source":"cnbc.com"}]}`))
	}))
	defer mxSrv.Close()
	mx := news.NewMarketauxClient(mxSrv.Client(), mxSrv.URL, secret, clock)
	mxItems, err := mx.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "NVIDIA stock", InstrumentKey: "STOCK:NVDA", Limit: 5})
	require.NoError(t, err)
	require.Len(t, mxItems, 1)
	assert.Equal(t, model.NewsProviderMarketaux, mxItems[0].Provider)

	// 3. Alpha Vantage (happy path + rate limit JSON Note)
	avSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, secret, r.URL.Query().Get("apikey"))
		if r.URL.Query().Get("tickers") == "CRYPTO:ETH" {
			_, _ = w.Write([]byte(`{"Information":"Our standard API rate limit is 25 requests per day."}`))
			return
		}
		assert.Equal(t, "AAPL", r.URL.Query().Get("tickers"))
		_, _ = w.Write([]byte(`{"feed":[{"title":"Apple earnings preview","url":"https://example.com/av-aapl","time_published":"20261227T133000","summary":"Analysts expect growth.","source":"Barrons"}]}`))
	}))
	defer avSrv.Close()
	av := news.NewAlphaVantageClient(avSrv.Client(), avSrv.URL, secret, clock)
	avItems, err := av.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Apple stock", InstrumentKey: "CEDEAR:AAPL", Limit: 5})
	require.NoError(t, err)
	require.Len(t, avItems, 1)
	assert.Equal(t, model.NewsProviderAlphaVantage, avItems[0].Provider)
	_, err = av.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Ethereum", InstrumentKey: "CRYPTO:ETH", Limit: 5})
	assert.True(t, news.IsRateLimited(err))

	// 4. GNews
	gnSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, secret, r.URL.Query().Get("apikey"))
		assert.Equal(t, "5", r.URL.Query().Get("max"))
		_, _ = w.Write([]byte(`{"articles":[{"title":"YPF invests in Vaca Muerta","description":"Shale output up.","url":"https://example.com/ypf","publishedAt":"2026-12-27T12:00:00Z","source":{"name":"Reuters"}}]}`))
	}))
	defer gnSrv.Close()
	gn := news.NewGNewsClient(gnSrv.Client(), gnSrv.URL, secret, clock)
	gnItems, err := gn.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "YPF", Limit: 5})
	require.NoError(t, err)
	require.Len(t, gnItems, 1)
	assert.Equal(t, model.NewsProviderGNews, gnItems[0].Provider)

	// 5. Alpaca News (reuses APCA-API-KEY-ID / APCA-API-SECRET-KEY headers)
	apSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, secret, r.Header.Get("APCA-API-KEY-ID"))
		assert.Equal(t, secret2, r.Header.Get("APCA-API-SECRET-KEY"))
		assert.Equal(t, "BTCUSD", r.URL.Query().Get("symbols"))
		_, _ = w.Write([]byte(`{"news":[{"headline":"Bitcoin breaks resistance","summary":"Strong volume.","source":"benzinga","url":"https://example.com/ap-btc","created_at":"2026-12-27T13:00:00Z","updated_at":"2026-12-27T13:10:00Z"}]}`))
	}))
	defer apSrv.Close()
	ap := news.NewAlpacaNewsClient(apSrv.Client(), apSrv.URL, secret, secret2, clock)
	apItems, err := ap.FetchNews(context.Background(), outbound.NewsFetchRequest{Query: "Bitcoin", InstrumentKey: "CRYPTO:BTC", Limit: 5})
	require.NoError(t, err)
	require.Len(t, apItems, 1)
	assert.Equal(t, model.NewsProviderAlpaca, apItems[0].Provider)
	require.NotNil(t, apItems[0].UpdatedAt)
}
