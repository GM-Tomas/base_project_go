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
	"github.com/shopspring/decimal"
)

const (
	defaultCoinGeckoBaseURL = "https://api.coingecko.com/api/v3"
	sourceCoinGecko         = "coingecko"
)

// commonCoinGeckoIDs maps popular crypto tickers directly to CoinGecko coin IDs so lookups avoid an
// extra /search round trip.
var commonCoinGeckoIDs = map[string]string{
	"BTC":   "bitcoin",
	"ETH":   "ethereum",
	"SOL":   "solana",
	"BNB":   "binancecoin",
	"XRP":   "ripple",
	"ADA":   "cardano",
	"DOGE":  "dogecoin",
	"AVAX":  "avalanche-2",
	"DOT":   "polkadot",
	"LINK":  "chainlink",
	"MATIC": "matic-network",
	"POL":   "polygon-ecosystem-token",
	"LTC":   "litecoin",
	"BCH":   "bitcoin-cash",
	"UNI":   "uniswap",
	"ATOM":  "cosmos",
	"NEAR":  "near",
	"ARB":   "arbitrum",
	"OP":    "optimism",
	"SUI":   "sui",
	"APT":   "aptos",
	"TRX":   "tron",
	"TON":   "the-open-network",
	"SHIB":  "shiba-inu",
	"PEPE":  "pepe",
	"HYPE":  "hyperliquid",
	"XMR":   "monero",
	"AAVE":  "aave",
	"MKR":   "maker",
	"ENA":   "ethena",
	"USDT":  "tether",
	"USDC":  "usd-coin",
	"DAI":   "dai",
}

// CoinGeckoClient fetches crypto USD prices as a fallback for tokens not listed on Binance.
// Works keyless (lower rate limit) or with a free CoinGecko Demo API key (100 req/min).
type CoinGeckoClient struct {
	baseURL string
	apiKey  string
	client  *http.Client
	clock   func() time.Time

	mu     sync.RWMutex
	idMemo map[string]string
}

func NewCoinGeckoClient(client *http.Client, baseURL, apiKey string, clock func() time.Time) *CoinGeckoClient {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultCoinGeckoBaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &CoinGeckoClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  strings.TrimSpace(apiKey),
		client:  client,
		clock:   clock,
		idMemo:  make(map[string]string),
	}
}

type coinGeckoPriceRow struct {
	USD          float64  `json:"usd"`
	USD24hChange *float64 `json:"usd_24h_change"`
}

// FetchCrypto resolves USD prices in a single /simple/price batch call.
func (c *CoinGeckoClient) FetchCrypto(ctx context.Context, symbols []string) (map[string]model.Quote, error) {
	now := c.clock()
	out := make(map[string]model.Quote, len(symbols))
	if len(symbols) == 0 {
		return out, nil
	}

	idToSym := make(map[string]string, len(symbols))
	ids := make([]string, 0, len(symbols))
	for _, raw := range symbols {
		sym := strings.ToUpper(strings.TrimSpace(raw))
		if sym == "" {
			continue
		}
		id, ok := c.resolveID(ctx, sym)
		if !ok {
			continue
		}
		if _, seen := idToSym[id]; !seen {
			idToSym[id] = sym
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}

	endpoint := c.baseURL + "/simple/price?ids=" + url.QueryEscape(strings.Join(ids, ",")) +
		"&vs_currencies=usd&include_24hr_change=true"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return out, err
	}
	if c.apiKey != "" {
		req.Header.Set("x-cg-demo-api-key", c.apiKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("coingecko returned status %d", resp.StatusCode)
	}

	var rows map[string]coinGeckoPriceRow
	if err := json.NewDecoder(resp.Body).Decode(&rows); err != nil {
		return out, err
	}
	for id, row := range rows {
		sym, ok := idToSym[id]
		if !ok || row.USD <= 0 {
			continue
		}
		q := model.Quote{
			Key:      model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: sym},
			Price:    decimal.NewFromFloat(row.USD),
			Currency: model.CurrencyUSD,
			Source:   sourceCoinGecko,
			QuotedAt: now,
		}
		if row.USD24hChange != nil {
			chg := decimal.NewFromFloat(*row.USD24hChange).Round(2)
			q.ChangePct = &chg
		}
		out[sym] = q
	}
	return out, nil
}

func (c *CoinGeckoClient) resolveID(ctx context.Context, sym string) (string, bool) {
	if id, ok := commonCoinGeckoIDs[sym]; ok {
		return id, true
	}
	c.mu.RLock()
	id, ok := c.idMemo[sym]
	c.mu.RUnlock()
	if ok {
		return id, id != ""
	}

	// Best-effort /search lookup for less common tickers; memoized so we don't repeat it.
	endpoint := c.baseURL + "/search?query=" + url.QueryEscape(sym)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", false
	}
	if c.apiKey != "" {
		req.Header.Set("x-cg-demo-api-key", c.apiKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var payload struct {
		Coins []struct {
			ID     string `json:"id"`
			Symbol string `json:"symbol"`
		} `json:"coins"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", false
	}
	for _, coin := range payload.Coins {
		if strings.EqualFold(coin.Symbol, sym) && coin.ID != "" {
			c.mu.Lock()
			c.idMemo[sym] = coin.ID
			c.mu.Unlock()
			return coin.ID, true
		}
	}
	c.mu.Lock()
	c.idMemo[sym] = ""
	c.mu.Unlock()
	return "", false
}
