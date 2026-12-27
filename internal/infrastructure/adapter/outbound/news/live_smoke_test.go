package news

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDefaultProviders_LiveSmoke verifies the real free news APIs (Google News RSS, GDELT DOC 2.0,
// and optionally The Guardian when GUARDIAN_API_KEY is set) when RUN_LIVE_NEWS_TESTS=1.
func TestDefaultProviders_LiveSmoke(t *testing.T) {
	if os.Getenv("RUN_LIVE_NEWS_TESTS") != "1" {
		t.Skip("set RUN_LIVE_NEWS_TESTS=1 to run live upstream news API smoke test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	google := NewGoogleNewsClient(nil, "", nil)
	googleAR := NewGoogleNewsARClient(nil, "", nil)
	yahoo := NewYahooFinanceClient(nil, "", nil)
	gdelt := NewGDELTClient(nil, "", nil)
	guardian := NewGuardianClient(nil, "", os.Getenv("GUARDIAN_API_KEY"), nil)

	for _, q := range []string{"Bitcoin", "Apple stock", "YPF", "obligaciones negociables Argentina", "Argentina sovereign bonds", "LECAP Argentina", "Argentine peso"} {
		t.Run("google_news/"+q, func(t *testing.T) {
			items, err := google.FetchNews(ctx, outbound.NewsFetchRequest{Query: q, Limit: 5})
			if IsRateLimited(err) {
				t.Logf("google_news %q hit transient 429 during burst test: %v", q, err)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, items, "expected real articles for %q", q)
			t.Logf("google_news %q -> %d articles", q, len(items))
			for i, a := range items {
				t.Logf("  [%d] %s | %s | %s", i+1, a.PublishedAt.Format(time.RFC3339), a.SourceName, a.Title)
				assert.NotEmpty(t, a.Title)
				assert.NotEmpty(t, a.URL)
				assert.False(t, isPlaceholderTitle(a.Title), "placeholder title leaked: %s", a.Title)
				assert.Equal(t, model.NewsProviderGoogleNews, a.Provider)
				assert.False(t, a.PublishedAt.IsZero())
				if i > 0 {
					assert.False(t, a.PublishedAt.After(items[i-1].PublishedAt), "articles must be sorted newest-first")
				}
			}
		})
	}

	for _, tc := range []outbound.NewsFetchRequest{
		{Query: "Argentina sovereign bonds", InstrumentKey: "ARG_BOND:AE38", Limit: 3},
		{Query: "LECAP Argentina", InstrumentKey: "ARG_NOTE:S31E5", Limit: 3},
		{Query: "obligaciones negociables Argentina", InstrumentKey: "ARG_ON:AEC3D", Limit: 3},
	} {
		t.Run("google_news_ar/"+tc.InstrumentKey, func(t *testing.T) {
			items, err := googleAR.FetchNews(ctx, tc)
			require.NoError(t, err)
			require.NotEmpty(t, items)
			for i, a := range items {
				t.Logf("  [%d] %s | %s | %s", i+1, a.PublishedAt.Format(time.RFC3339), a.SourceName, a.Title)
				assert.Equal(t, model.NewsProviderGoogleNewsAR, a.Provider)
			}
		})
	}

	for _, tc := range []outbound.NewsFetchRequest{
		{Query: "Apple stock", InstrumentKey: "CEDEAR:AAPL", Limit: 3},
		{Query: "Bitcoin", InstrumentKey: "CRYPTO:BTC", Limit: 3},
	} {
		t.Run("yahoo_finance/"+tc.InstrumentKey, func(t *testing.T) {
			items, err := yahoo.FetchNews(ctx, tc)
			require.NoError(t, err)
			require.NotEmpty(t, items)
			for i, a := range items {
				t.Logf("  [%d] %s | %s | %s", i+1, a.PublishedAt.Format(time.RFC3339), a.SourceName, a.Title)
				assert.Equal(t, model.NewsProviderYahooFinance, a.Provider)
			}
		})
	}

	t.Run("gdelt/combined", func(t *testing.T) {
		combined := gdelt.CombineQueries([]string{"Bitcoin", "Apple stock", "bonos argentinos OR AE38"})
		t.Logf("GDELT combined query: %s", combined)
		items, err := gdelt.FetchNews(ctx, outbound.NewsFetchRequest{Query: combined, Limit: 10})
		if IsRateLimited(err) || errors.Is(err, context.DeadlineExceeded) {
			t.Logf("GDELT throttled/timed out under public IP limits (expected graceful degradation): %v", err)
			return
		}
		require.NoError(t, err)
		t.Logf("gdelt %q -> %d articles", combined, len(items))
		for i, a := range items {
			t.Logf("  [%d] %s | %s | %s | %s", i+1, a.PublishedAt.Format(time.RFC3339), a.SourceName, a.Title, a.URL)
			assert.NotEmpty(t, a.Title)
			assert.NotEmpty(t, a.URL)
			assert.Equal(t, model.NewsProviderGDELT, a.Provider)
		}
	})

	t.Run("guardian/optional", func(t *testing.T) {
		if !guardian.Enabled() {
			t.Skip("GUARDIAN_API_KEY not set")
		}
		items, err := guardian.FetchNews(ctx, outbound.NewsFetchRequest{Query: "Bitcoin", Limit: 5})
		require.NoError(t, err)
		t.Logf("guardian -> %d articles", len(items))
		assert.NotEmpty(t, items)
	})
}
