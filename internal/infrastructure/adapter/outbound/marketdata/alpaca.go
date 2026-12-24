package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/shopspring/decimal"
)

const (
	defaultAlpacaBaseURL = "https://data.alpaca.markets"
	sourceAlpaca         = "alpaca"
)

// AlpacaClient fetches real-time US equity & ETF snapshots (IEX feed) in a single batch HTTP call.
// Enabled automatically when ALPACA_API_KEY and ALPACA_API_SECRET are configured.
type AlpacaClient struct {
	baseURL   string
	apiKey    string
	apiSecret string
	client    *http.Client
	clock     func() time.Time
}

func NewAlpacaClient(client *http.Client, baseURL, apiKey, apiSecret string, clock func() time.Time) *AlpacaClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultAlpacaBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &AlpacaClient{
		baseURL:   strings.TrimRight(baseURL, "/"),
		apiKey:    strings.TrimSpace(apiKey),
		apiSecret: strings.TrimSpace(apiSecret),
		client:    client,
		clock:     clock,
	}
}

// Enabled reports whether Alpaca credentials were provided.
func (c *AlpacaClient) Enabled() bool {
	return c != nil && c.apiKey != "" && c.apiSecret != ""
}

type alpacaSnapshot struct {
	LatestTrade *struct {
		Price float64 `json:"p"`
		Time  string  `json:"t"`
	} `json:"latestTrade"`
	DailyBar *struct {
		Close float64 `json:"c"`
	} `json:"dailyBar"`
	PrevDailyBar *struct {
		Close float64 `json:"c"`
	} `json:"prevDailyBar"`
}

// FetchUSStocks fetches batch IEX snapshots for plain US tickers (tickers containing exchange suffixes
// like ".L" or ".DE" are skipped so Yahoo Finance handles them).
func (c *AlpacaClient) FetchUSStocks(ctx context.Context, symbols []string) (map[string]model.Quote, error) {
	out := make(map[string]model.Quote)
	if !c.Enabled() || len(symbols) == 0 {
		return out, nil
	}
	usSymbols := make([]string, 0, len(symbols))
	for _, raw := range symbols {
		sym := strings.ToUpper(strings.TrimSpace(raw))
		if sym == "" || strings.ContainsAny(sym, ".=") {
			continue
		}
		usSymbols = append(usSymbols, sym)
	}
	if len(usSymbols) == 0 {
		return out, nil
	}

	endpoint := c.baseURL + "/v2/stocks/snapshots?symbols=" + url.QueryEscape(strings.Join(usSymbols, ",")) + "&feed=iex"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("APCA-API-KEY-ID", c.apiKey)
	req.Header.Set("APCA-API-SECRET-KEY", c.apiSecret)

	resp, err := c.client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("alpaca returned status %d", resp.StatusCode)
	}

	var snapshots map[string]alpacaSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snapshots); err != nil {
		return out, err
	}
	now := c.clock()
	for sym, snap := range snapshots {
		var px float64
		quotedAt := now
		if snap.LatestTrade != nil && snap.LatestTrade.Price > 0 {
			px = snap.LatestTrade.Price
			quotedAt = parseISOOrNow(snap.LatestTrade.Time, now)
		} else if snap.DailyBar != nil && snap.DailyBar.Close > 0 {
			px = snap.DailyBar.Close
		} else if snap.PrevDailyBar != nil && snap.PrevDailyBar.Close > 0 {
			px = snap.PrevDailyBar.Close
		}
		if px <= 0 {
			continue
		}
		q := model.Quote{
			Key:      model.InstrumentKey{Kind: model.AssetKindStock, Symbol: strings.ToUpper(sym)},
			Price:    decimal.NewFromFloat(px),
			Currency: model.CurrencyUSD,
			Source:   sourceAlpaca,
			QuotedAt: quotedAt,
		}
		if snap.PrevDailyBar != nil && snap.PrevDailyBar.Close > 0 {
			chg := decimal.NewFromFloat(((px - snap.PrevDailyBar.Close) / snap.PrevDailyBar.Close) * 100).Round(2)
			q.ChangePct = &chg
		}
		out[strings.ToUpper(sym)] = q
	}
	return out, nil
}
