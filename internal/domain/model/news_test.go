package model_test

import (
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func strPtr(s string) *string     { return &s }
func timePtr(t time.Time) *time.Time { return &t }

func TestParseAndValidateNewsHelpers(t *testing.T) {
	p, err := model.ParseNewsProvider(" Google_News ")
	require.NoError(t, err)
	assert.Equal(t, model.NewsProviderGoogleNews, p)

	p, err = model.ParseNewsProvider("GDELT")
	require.NoError(t, err)
	assert.Equal(t, model.NewsProviderGDELT, p)

	p, err = model.ParseNewsProvider("guardian")
	require.NoError(t, err)
	assert.Equal(t, model.NewsProviderGuardian, p)

	_, err = model.ParseNewsProvider("reuters")
	assert.ErrorIs(t, err, model.ErrInvalidNewsProvider)

	q, err := model.ValidateNewsQuery("  Bitcoin   ETF  ")
	require.NoError(t, err)
	assert.Equal(t, "Bitcoin ETF", q)

	_, err = model.ValidateNewsQuery("   ")
	assert.ErrorIs(t, err, model.ErrInvalidNewsQuery)

	long := make([]rune, model.MaxNewsQueryLength+1)
	for i := range long {
		long[i] = 'a'
	}
	_, err = model.ValidateNewsQuery(string(long))
	assert.ErrorIs(t, err, model.ErrInvalidNewsQuery)
}

func TestCanonicalizeNewsURL(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{
			in:   "https://www.Example.com/news/bitcoin-rally/?utm_source=rss&utm_medium=feed&id=42&fbclid=abc#section",
			want: "https://example.com/news/bitcoin-rally?id=42",
		},
		{
			in:   "http://example.com:80/path/",
			want: "http://example.com/path",
		},
		{
			in:   "https://news.google.com/rss/articles/CBMi123?oc=5",
			want: "https://news.google.com/rss/articles/CBMi123",
		},
		{
			in:   "https://example.com:8443/article?b=2&a=1",
			want: "https://example.com:8443/article?a=1&b=2",
		},
		{
			in:   "   ",
			want: "",
		},
	}
	for _, tc := range cases {
		assert.Equal(t, tc.want, model.CanonicalizeNewsURL(tc.in), tc.in)
	}
}

func TestNewsTitleSimilarity(t *testing.T) {
	sim := model.NewsTitleSimilarity(
		"Bitcoin surges past $100,000 on ETF inflows!",
		"Bitcoin surges past 100,000 amid strong ETF inflows",
	)
	assert.GreaterOrEqual(t, sim, 0.72)

	diff := model.NewsTitleSimilarity(
		"Bitcoin hits record high on ETF demand",
		"Apple announces new M5 MacBook Pro lineup",
	)
	assert.Less(t, diff, 0.3)

	assert.Equal(t, 1.0, model.NewsTitleSimilarity("Acción de YPF sube", "accion de ypf sube"))
	assert.Equal(t, 0.0, model.NewsTitleSimilarity("", "Bitcoin"))
}

func TestDeduplicateAndSortNews(t *testing.T) {
	t1 := time.Date(2026, 12, 27, 1, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 12, 27, 3, 0, 0, 0, time.UTC)
	upd := time.Date(2026, 12, 27, 3, 15, 0, 0, time.UTC)

	input := []model.NewsArticle{
		// Empty URL dropped
		{Title: "Bad", URL: " ", PublishedAt: t3, Provider: model.NewsProviderGDELT},
		// Duplicate URL (tracking param + www + trailing slash): Guardian version is richer and must win
		{
			Title:       "Bitcoin surges past $100k",
			SourceName:  "Example News",
			URL:         "https://www.theguardian.com/business/btc-100k/?utm_source=rss",
			PublishedAt: t2,
			Provider:    model.NewsProviderGDELT,
		},
		{
			Title:          "Bitcoin surges past $100k",
			SourceName:     "The Guardian",
			URL:            "https://theguardian.com/business/btc-100k",
			PublishedAt:    t2,
			UpdatedAt:      timePtr(upd),
			Provider:       model.NewsProviderGuardian,
			ContentPreview: strPtr("Bitcoin climbed above $100,000 today following institutional demand."),
		},
		// Near-duplicate headline across Google News and GDELT: merge & keep richer metadata
		{
			Title:       "NVIDIA unveils next generation AI chips for datacenters",
			SourceName:  "Reuters",
			URL:         "https://news.google.com/rss/articles/abc123?oc=5",
			PublishedAt: t3,
			Provider:    model.NewsProviderGoogleNews,
		},
		{
			Title:       "NVIDIA unveils next generation AI chips for datacenters today",
			SourceName:  "reuters.com",
			URL:         "https://reuters.com/tech/nvidia-ai-chips",
			PublishedAt: t3,
			Provider:    model.NewsProviderGDELT,
		},
		// Distinct older story
		{
			Title:       "Apple reports record services revenue in Q4",
			SourceName:  "CNBC",
			URL:         "https://cnbc.com/apple-q4",
			PublishedAt: t1,
			Provider:    model.NewsProviderGoogleNews,
		},
	}

	got := model.DeduplicateAndSortNews(input, model.DefaultTitleSimilarityThreshold)
	require.Len(t, got, 3)

	// Newest first: t3, t2, t1
	assert.Equal(t, t3, got[0].PublishedAt)
	assert.Equal(t, "https://reuters.com/tech/nvidia-ai-chips", got[0].URL) // preferred non-redirect URL
	assert.Equal(t, t2, got[1].PublishedAt)
	assert.Equal(t, model.NewsProviderGuardian, got[1].Provider)
	require.NotNil(t, got[1].UpdatedAt)
	assert.Equal(t, upd, *got[1].UpdatedAt)
	require.NotNil(t, got[1].ContentPreview)
	assert.Equal(t, t1, got[2].PublishedAt)
}

func TestBuildPortfolioNewsQueries_MarketAndManual(t *testing.T) {
	uid := model.NewUserId(model.NewHoldingId().UUID())
	now := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)

	btcInst := &model.Instrument{Kind: model.AssetKindCrypto, Symbol: "BTC", QuoteCurrency: model.CurrencyUSD, PricingUnit: 1}
	qtyBTC := decimal.RequireFromString("0.5")
	aaplInst := &model.Instrument{Kind: model.AssetKindCEDEAR, Symbol: "AAPL", QuoteCurrency: model.CurrencyARS, PricingUnit: 1}
	qtyAAPL := decimal.RequireFromString("10")
	bondInst := &model.Instrument{Kind: model.AssetKindArgBond, Symbol: "AE38", QuoteCurrency: model.CurrencyUSD, PricingUnit: 100}
	qtyBond := decimal.RequireFromString("1000")
	onInst := &model.Instrument{Kind: model.AssetKindArgON, Symbol: "AEC3D", QuoteCurrency: model.CurrencyUSD, PricingUnit: 100}
	qtyON := decimal.RequireFromString("500")
	noteInst := &model.Instrument{Kind: model.AssetKindArgNote, Symbol: "S31E5", QuoteCurrency: model.CurrencyARS, PricingUnit: 100}

	holdings := []model.Holding{
		{Id: model.NewHoldingId(), UserId: uid, Name: "Bitcoin Ledger", Value: model.MustMoneyFromFloat(5000), PricingMode: model.PricingModeMarket, Quantity: &qtyBTC, Instrument: btcInst, CreatedAt: now},
		{Id: model.NewHoldingId(), UserId: uid, Name: "Bitcoin Binance", Value: model.MustMoneyFromFloat(3000), PricingMode: model.PricingModeMarket, Quantity: &qtyBTC, Instrument: btcInst, CreatedAt: now}, // duplicate query
		{Id: model.NewHoldingId(), UserId: uid, Name: "Apple CEDEAR", Value: model.MustMoneyFromFloat(2000), PricingMode: model.PricingModeMarket, Quantity: &qtyAAPL, Instrument: aaplInst, CreatedAt: now},
		{Id: model.NewHoldingId(), UserId: uid, Name: "Bono AE38", Value: model.MustMoneyFromFloat(1500), PricingMode: model.PricingModeMarket, Quantity: &qtyBond, Instrument: bondInst, CreatedAt: now},
		{Id: model.NewHoldingId(), UserId: uid, Name: "ON AEC3D", Value: model.MustMoneyFromFloat(1300), PricingMode: model.PricingModeMarket, Quantity: &qtyON, Instrument: onInst, CreatedAt: now},
		{Id: model.NewHoldingId(), UserId: uid, Name: "Letra S31E5", Value: model.MustMoneyFromFloat(1250), PricingMode: model.PricingModeMarket, Quantity: &qtyON, Instrument: noteInst, CreatedAt: now},
		{Id: model.NewHoldingId(), UserId: uid, Name: "Mercado Libre", Value: model.MustMoneyFromFloat(1200), PricingMode: model.PricingModeManual, CreatedAt: now},
	}

	queries := model.BuildPortfolioNewsQueries(holdings, 6)
	require.Len(t, queries, 6)
	assert.Equal(t, "Bitcoin", queries[0].Query)
	assert.Equal(t, "CRYPTO:BTC", queries[0].InstrumentKey)
	assert.Equal(t, "Apple stock", queries[1].Query)
	assert.Equal(t, "CEDEAR:AAPL", queries[1].InstrumentKey)
	assert.Equal(t, `"bonos argentinos" OR AE38`, queries[2].Query)
	assert.Equal(t, "ARG_BOND:AE38", queries[2].InstrumentKey)
	assert.Equal(t, "obligaciones negociables Argentina", queries[3].Query)
	assert.Equal(t, "ARG_ON:AEC3D", queries[3].InstrumentKey)
	assert.Equal(t, "LECAP OR letras Argentina", queries[4].Query)
	assert.Equal(t, "ARG_NOTE:S31E5", queries[4].InstrumentKey)
	assert.Equal(t, "Mercado Libre", queries[5].Query)
	assert.Empty(t, queries[5].InstrumentKey)
}
