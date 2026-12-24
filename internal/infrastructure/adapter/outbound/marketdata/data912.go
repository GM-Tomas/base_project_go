package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/shopspring/decimal"
)

const (
	defaultData912BaseURL = "https://data912.com"
	sourceData912         = "data912"
	defaultPanelTTL       = 60 * time.Second
)

// Data912Client fetches Argentine BYMA panels (CEDEARs, ONs, bonds, notes, equities) and US equities/ADRs
// from data912.com. Panels are cached briefly in memory so multiple lookups against the same panel cost
// one HTTP round trip, while only the caller's requested symbols are returned and persisted to MongoDB.
type Data912Client struct {
	baseURL  string
	client   *http.Client
	clock    func() time.Time
	panelTTL time.Duration

	mu     sync.RWMutex
	panels map[string]cachedData912Panel
}

type cachedData912Panel struct {
	rows      map[string]data912Row
	fetchedAt time.Time
}

type data912Row struct {
	Symbol    string   `json:"symbol"`
	Close     float64  `json:"c"`
	Bid       float64  `json:"px_bid"`
	Ask       float64  `json:"px_ask"`
	PctChange *float64 `json:"pct_change"`
}

func (r data912Row) bestPrice() float64 {
	if r.Close > 0 {
		return r.Close
	}
	if r.Bid > 0 && r.Ask > 0 {
		return (r.Bid + r.Ask) / 2
	}
	if r.Bid > 0 {
		return r.Bid
	}
	if r.Ask > 0 {
		return r.Ask
	}
	return 0
}

func NewData912Client(client *http.Client, baseURL string, clock func() time.Time) *Data912Client {
	if client == nil {
		client = defaultHTTPClient()
	}
	if baseURL == "" {
		baseURL = defaultData912BaseURL
	}
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &Data912Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		client:   client,
		clock:    clock,
		panelTTL: defaultPanelTTL,
		panels:   make(map[string]cachedData912Panel),
	}
}

func data912PanelForKind(kind model.AssetKind) (string, bool) {
	switch kind {
	case model.AssetKindCEDEAR:
		return "/live/arg_cedears", true
	case model.AssetKindArgON:
		return "/live/arg_corp", true
	case model.AssetKindArgBond:
		return "/live/arg_bonds", true
	case model.AssetKindArgNote:
		return "/live/arg_notes", true
	case model.AssetKindArgStock:
		return "/live/arg_stocks", true
	case model.AssetKindStock:
		return "/live/usa_stocks", true
	default:
		return "", false
	}
}

// FetchKind fetches quotes for the requested symbols belonging to one AssetKind.
func (c *Data912Client) FetchKind(ctx context.Context, kind model.AssetKind, symbols []string) (map[string]model.Quote, error) {
	path, ok := data912PanelForKind(kind)
	if !ok || len(symbols) == 0 {
		return map[string]model.Quote{}, nil
	}

	rows, fetchedAt, err := c.getPanel(ctx, path)
	if err != nil {
		return nil, err
	}

	out := make(map[string]model.Quote, len(symbols))
	for _, raw := range symbols {
		sym := strings.ToUpper(strings.TrimSpace(raw))
		row, exists := rows[sym]
		if !exists {
			continue
		}
		px := row.bestPrice()
		if px <= 0 {
			continue
		}
		q := model.Quote{
			Key:      model.InstrumentKey{Kind: kind, Symbol: sym},
			Price:    decimal.NewFromFloat(px),
			Currency: inferData912Currency(kind, sym, px, rows),
			Source:   sourceData912,
			QuotedAt: fetchedAt,
		}
		if row.PctChange != nil {
			chg := decimal.NewFromFloat(*row.PctChange).Round(2)
			q.ChangePct = &chg
		}
		out[sym] = q
	}

	// For US stocks, also check usa_adrs for any symbols not found in usa_stocks (e.g. Argentine ADRs).
	if kind == model.AssetKindStock && len(out) < len(symbols) {
		if adrRows, adrAt, adrErr := c.getPanel(ctx, "/live/usa_adrs"); adrErr == nil {
			for _, raw := range symbols {
				sym := strings.ToUpper(strings.TrimSpace(raw))
				if _, found := out[sym]; found {
					continue
				}
				row, exists := adrRows[sym]
				if !exists {
					continue
				}
				px := row.bestPrice()
				if px <= 0 {
					continue
				}
				q := model.Quote{
					Key:      model.InstrumentKey{Kind: kind, Symbol: sym},
					Price:    decimal.NewFromFloat(px),
					Currency: model.CurrencyUSD,
					Source:   sourceData912,
					QuotedAt: adrAt,
				}
				if row.PctChange != nil {
					chg := decimal.NewFromFloat(*row.PctChange).Round(2)
					q.ChangePct = &chg
				}
				out[sym] = q
			}
		}
	}

	return out, nil
}

func (c *Data912Client) getPanel(ctx context.Context, path string) (map[string]data912Row, time.Time, error) {
	now := c.clock()
	c.mu.RLock()
	cached, ok := c.panels[path]
	c.mu.RUnlock()
	if ok && now.Sub(cached.fetchedAt) < c.panelTTL {
		return cached.rows, cached.fetchedAt, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, time.Time{}, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, time.Time{}, fmt.Errorf("data912 %s returned status %d", path, resp.StatusCode)
	}

	var list []data912Row
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, time.Time{}, err
	}
	rows := make(map[string]data912Row, len(list))
	for _, r := range list {
		sym := strings.ToUpper(strings.TrimSpace(r.Symbol))
		if sym == "" {
			continue
		}
		rows[sym] = r
	}
	c.mu.Lock()
	c.panels[path] = cachedData912Panel{rows: rows, fetchedAt: now}
	c.mu.Unlock()
	return rows, now, nil
}

// inferData912Currency determines whether a Data912 row is quoted in USD or ARS.
// Data912 omits denominationCcy, so we use mathematically reliable BYMA structure checks:
//   - US stocks are always USD.
//   - Argentine local stocks are ARS unless a base ticker exists at >200x price (e.g. GGALD vs GGAL).
//   - For CEDEARs, tickers like AMD/MCD/BAC/C end in D or C even in ARS! Checking whether the base symbol
//     without the trailing D/C exists in the same panel at >200x the price distinguishes AMDD (USD) from AMD (ARS).
//   - For Argentine ONs (5-char tickers: O=ARS, D=USD MEP, C=USD CCL) and bonds/notes, USD instruments
//     trade around ~15–200 per 100 VN while ARS instruments trade around ~20,000–300,000 per 100 VN.
func inferData912Currency(kind model.AssetKind, sym string, price float64, panel map[string]data912Row) string {
	if kind == model.AssetKindStock {
		return model.CurrencyUSD
	}
	last := byte(0)
	if len(sym) > 0 {
		last = sym[len(sym)-1]
	}

	// Pair ratio check: if sym ends in D or C and its base ticker (without D/C) exists at >200x price,
	// sym is unambiguously the USD-settled species of that ARS ticker.
	if (last == 'D' || last == 'C') && len(sym) >= 2 {
		base := sym[:len(sym)-1]
		if baseRow, ok := panel[base]; ok {
			if basePx := baseRow.bestPrice(); basePx > 0 && basePx/price > 200 {
				return model.CurrencyUSD
			}
		}
	}

	switch kind {
	case model.AssetKindArgON:
		// BYMA corporate bonds: 5-char species ending in D (MEP) or C (CCL) are USD; O is ARS.
		if (last == 'D' || last == 'C') && price < 500 {
			return model.CurrencyUSD
		}
		if last == 'O' && price >= 500 {
			return model.CurrencyARS
		}
		// Fallback price magnitude heuristic for 100-VN corporate debt.
		if price < 500 {
			return model.CurrencyUSD
		}
		return model.CurrencyARS

	case model.AssetKindArgBond, model.AssetKindArgNote:
		if (last == 'D' || last == 'C') && price < 500 {
			return model.CurrencyUSD
		}
		return model.CurrencyARS

	case model.AssetKindCEDEAR:
		// If no ARS sibling was found in the panel, a trailing D/C with a small price (<500) is USD;
		// ARS CEDEARs trade in thousands of pesos (or hundreds for tiny stocks with high ratios).
		if (last == 'D' || last == 'C') && len(sym) >= 2 && price < 250 {
			// Guard known ARS CEDEARs ending in C/D only when no sibling exists: check if sym+"D" exists!
			if _, hasUSDVariant := panel[sym+"D"]; hasUSDVariant {
				return model.CurrencyARS
			}
			if _, hasCCLVariant := panel[sym+"C"]; hasCCLVariant {
				return model.CurrencyARS
			}
			return model.CurrencyUSD
		}
		return model.CurrencyARS

	default:
		return model.CurrencyARS
	}
}
