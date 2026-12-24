package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/parallel"
	"github.com/shopspring/decimal"
)

const (
	defaultYahooBaseURL = "https://query1.finance.yahoo.com"
	sourceYahoo         = "yahoo"
)

// YahooClient fetches global stock, ETF, and commodity quotes via Yahoo Finance's public chart endpoint.
// Used for non-US international stocks/ETFs (e.g. CSPX.L, VWRA.L, IWDA.AS, PETR4.SA) and as fallback for US stocks.
type YahooClient struct {
	baseURL string
	client  *http.Client
	clock   func() time.Time

	fxMu    sync.RWMutex
	fxCache map[string]cachedYahooFX
}

type cachedYahooFX struct {
	rate      decimal.Decimal
	fetchedAt time.Time
}

func NewYahooClient(client *http.Client, baseURL string, clock func() time.Time) *YahooClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultYahooBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &YahooClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  client,
		clock:   clock,
		fxCache: make(map[string]cachedYahooFX),
	}
}

type yahooChartResp struct {
	Chart struct {
		Result []struct {
			Meta struct {
				Currency           string  `json:"currency"`
				Symbol             string  `json:"symbol"`
				RegularMarketPrice float64 `json:"regularMarketPrice"`
				PreviousClose      float64 `json:"chartPreviousClose"`
				RegularMarketTime  int64   `json:"regularMarketTime"`
			} `json:"meta"`
		} `json:"result"`
	} `json:"chart"`
}

// FetchStocks fetches quotes for the given STOCK symbols concurrently (bounded per-symbol).
// Non-USD/non-ARS currencies (e.g. EUR, GBP, GBp pence) are automatically converted to USD via Yahoo FX.
func (c *YahooClient) FetchStocks(ctx context.Context, symbols []string) (map[string]model.Quote, error) {
	out := make(map[string]model.Quote, len(symbols))
	if len(symbols) == 0 {
		return out, nil
	}

	var (
		mu       sync.Mutex
		firstErr error
	)
	tasks := make([]func(context.Context) error, 0, len(symbols))
	for _, raw := range symbols {
		sym := strings.ToUpper(strings.TrimSpace(raw))
		if sym == "" {
			continue
		}
		tasks = append(tasks, func(ctx context.Context) error {
			q, err := c.fetchOne(ctx, sym)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return nil // never cancel sibling symbols if one ticker fails
			}
			out[sym] = q
			return nil
		})
	}
	_ = parallel.Run(ctx, tasks...)
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func (c *YahooClient) fetchOne(ctx context.Context, sym string) (model.Quote, error) {
	meta, err := c.fetchMeta(ctx, sym)
	if err != nil {
		return model.Quote{}, err
	}
	px := meta.RegularMarketPrice
	if px <= 0 {
		px = meta.PreviousClose
	}
	if px <= 0 {
		return model.Quote{}, fmt.Errorf("yahoo returned non-positive price for %s", sym)
	}
	now := c.clock()
	quotedAt := now
	if meta.RegularMarketTime > 0 {
		quotedAt = time.Unix(meta.RegularMarketTime, 0).UTC()
	}

	price := decimal.NewFromFloat(px)
	currency := strings.TrimSpace(meta.Currency)
	switch currency {
	case "", model.CurrencyUSD:
		currency = model.CurrencyUSD
	case model.CurrencyARS:
		currency = model.CurrencyARS
	default:
		// Handle pence ("GBp" / "GBX") and other major currencies (EUR, GBP, CAD, CHF, JPY, BRL...) -> USD.
		factor := decimal.NewFromInt(1)
		iso := strings.ToUpper(currency)
		if currency == "GBp" || iso == "GBX" {
			iso = "GBP"
			factor = decimal.NewFromFloat(0.01)
		}
		fxRate, err := c.usdRate(ctx, iso)
		if err != nil || !fxRate.IsPositive() {
			return model.Quote{}, fmt.Errorf("yahoo could not convert %s to USD: %w", currency, err)
		}
		price = price.Mul(factor).Mul(fxRate).Round(6)
		currency = model.CurrencyUSD
	}

	q := model.Quote{
		Key:      model.InstrumentKey{Kind: model.AssetKindStock, Symbol: sym},
		Price:    price,
		Currency: currency,
		Source:   sourceYahoo,
		QuotedAt: quotedAt,
	}
	if meta.PreviousClose > 0 && meta.RegularMarketPrice > 0 {
		chg := decimal.NewFromFloat(((meta.RegularMarketPrice - meta.PreviousClose) / meta.PreviousClose) * 100).Round(2)
		q.ChangePct = &chg
	}
	return q, nil
}

func (c *YahooClient) usdRate(ctx context.Context, iso string) (decimal.Decimal, error) {
	now := c.clock()
	c.fxMu.RLock()
	cached, ok := c.fxCache[iso]
	c.fxMu.RUnlock()
	if ok && now.Sub(cached.fetchedAt) < 15*time.Minute {
		return cached.rate, nil
	}

	meta, err := c.fetchMeta(ctx, iso+"USD=X")
	if err != nil || meta.RegularMarketPrice <= 0 {
		// Try inverse pair (e.g. USDJPY=X -> 1 / rate).
		inv, invErr := c.fetchMeta(ctx, "USD"+iso+"=X")
		if invErr != nil || inv.RegularMarketPrice <= 0 {
			return decimal.Zero, fmt.Errorf("missing FX rate for %s", iso)
		}
		rate := decimal.NewFromInt(1).DivRound(decimal.NewFromFloat(inv.RegularMarketPrice), 8)
		c.fxMu.Lock()
		c.fxCache[iso] = cachedYahooFX{rate: rate, fetchedAt: now}
		c.fxMu.Unlock()
		return rate, nil
	}
	rate := decimal.NewFromFloat(meta.RegularMarketPrice)
	c.fxMu.Lock()
	c.fxCache[iso] = cachedYahooFX{rate: rate, fetchedAt: now}
	c.fxMu.Unlock()
	return rate, nil
}

func (c *YahooClient) fetchMeta(ctx context.Context, symbol string) (struct {
	Currency           string  `json:"currency"`
	Symbol             string  `json:"symbol"`
	RegularMarketPrice float64 `json:"regularMarketPrice"`
	PreviousClose      float64 `json:"chartPreviousClose"`
	RegularMarketTime  int64   `json:"regularMarketTime"`
}, error) {
	var empty struct {
		Currency           string  `json:"currency"`
		Symbol             string  `json:"symbol"`
		RegularMarketPrice float64 `json:"regularMarketPrice"`
		PreviousClose      float64 `json:"chartPreviousClose"`
		RegularMarketTime  int64   `json:"regularMarketTime"`
	}
	endpoint := c.baseURL + "/v8/finance/chart/" + url.PathEscape(symbol) + "?interval=1d&range=1d"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return empty, err
	}
	req.Header.Set("User-Agent", defaultUserAgent)

	resp, err := c.client.Do(req)
	if err != nil {
		return empty, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return empty, fmt.Errorf("yahoo returned status %d for %s", resp.StatusCode, symbol)
	}

	var parsed yahooChartResp
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return empty, err
	}
	if len(parsed.Chart.Result) == 0 {
		return empty, fmt.Errorf("yahoo returned empty chart for %s", symbol)
	}
	return parsed.Chart.Result[0].Meta, nil
}
