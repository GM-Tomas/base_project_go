package model

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
	"golang.org/x/text/unicode/norm"
)

// NewsProvider identifies an upstream free news source.
type NewsProvider string

const (
	NewsProviderGoogleNews   NewsProvider = "google_news"
	NewsProviderGoogleNewsAR NewsProvider = "google_news_ar"
	NewsProviderYahooFinance NewsProvider = "yahoo_finance"
	NewsProviderGDELT        NewsProvider = "gdelt"
	NewsProviderGuardian     NewsProvider = "guardian"
	NewsProviderFinnhub      NewsProvider = "finnhub"
	NewsProviderMarketaux    NewsProvider = "marketaux"
	NewsProviderAlphaVantage NewsProvider = "alphavantage"
	NewsProviderGNews        NewsProvider = "gnews"
	NewsProviderAlpaca       NewsProvider = "alpaca"

	// NewsProviderAll expands a request to query every configured provider.
	NewsProviderAll NewsProvider = "all"
)

// DefaultNewsProviders is queried when callers do not specify providers (fast, keyless, real-time).
var DefaultNewsProviders = []NewsProvider{
	NewsProviderGoogleNews,
}

// NewsProviders lists every supported news source in default display/priority order.
var NewsProviders = []NewsProvider{
	NewsProviderGoogleNews,
	NewsProviderGoogleNewsAR,
	NewsProviderYahooFinance,
	NewsProviderGDELT,
	NewsProviderGuardian,
	NewsProviderFinnhub,
	NewsProviderMarketaux,
	NewsProviderAlphaVantage,
	NewsProviderGNews,
	NewsProviderAlpaca,
}

const (
	NewsStatusOK          = "ok"
	NewsStatusSkipped     = "skipped"
	NewsStatusRateLimited = "rate_limited"
	NewsStatusError       = "error"
)

const (
	MaxNewsQueryLength              = 120
	DefaultNewsLimit                = 25
	MaxNewsLimit                    = 100
	DefaultPortfolioNewsAssets      = 5
	MaxPortfolioNewsAssets          = 10
	DefaultTitleSimilarityThreshold = 0.72
	overlapSimilarityThreshold      = 0.85
	minOverlapTokens                = 4
)

var (
	ErrInvalidNewsQuery    = fmt.Errorf("q must be between 1 and %d characters", MaxNewsQueryLength)
	ErrInvalidNewsLimit    = fmt.Errorf("limit must be between 1 and %d", MaxNewsLimit)
	ErrInvalidNewsProvider = fmt.Errorf("provider must be one of %s, or all", joined(NewsProviders))
	ErrInvalidMaxAssets    = fmt.Errorf("maxAssets must be between 1 and %d", MaxPortfolioNewsAssets)
)

// ParseNewsProvider reads a news provider identifier case-insensitively.
func ParseNewsProvider(raw string) (NewsProvider, error) {
	p := NewsProvider(strings.ToLower(strings.TrimSpace(raw)))
	if slices.Contains(NewsProviders, p) {
		return p, nil
	}
	return "", fmt.Errorf("%w (got %q)", ErrInvalidNewsProvider, raw)
}

// ValidateNewsQuery trims and validates a news search query.
func ValidateNewsQuery(raw string) (string, error) {
	q := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if q == "" || len([]rune(q)) > MaxNewsQueryLength {
		return "", ErrInvalidNewsQuery
	}
	return q, nil
}

// NewsArticle is a normalized news item across all supported free news providers.
type NewsArticle struct {
	Title          string
	SourceName     string
	URL            string
	PublishedAt    time.Time
	UpdatedAt      *time.Time
	Provider       NewsProvider
	ContentPreview *string
}

// NewsProviderStatus summarizes the outcome of querying one upstream news provider.
type NewsProviderStatus struct {
	Provider NewsProvider
	Status   string
	Count    int
	Error    string
}

// AssetNewsQuery describes a search query derived from a user's holding or explicit search term.
type AssetNewsQuery struct {
	Query         string
	HoldingName   string
	InstrumentKey string
	ValueUsd      decimal.Decimal
}

var trackingQueryParams = map[string]bool{
	"fbclid":            true,
	"gclid":             true,
	"yclid":             true,
	"mc_cid":            true,
	"mc_eid":            true,
	"ref":               true,
	"ref_src":           true,
	"oc":                true,
	"guccounter":        true,
	"guce_referrer":     true,
	"guce_referrer_sig": true,
}

// CanonicalizeNewsURL normalizes a news URL for deduplication (lowercase scheme/host, no www.,
// no fragment, no tracking query params, no trailing slash on non-root paths).
func CanonicalizeNewsURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.ToLower(trimmed)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	if port := u.Port(); port != "" &&
		!((u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443")) {
		u.Host = host + ":" + port
	} else {
		u.Host = host
	}
	u.Fragment = ""
	u.RawFragment = ""

	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			lk := strings.ToLower(k)
			if strings.HasPrefix(lk, "utm_") || trackingQueryParams[lk] {
				q.Del(k)
			}
		}
		u.RawQuery = q.Encode()
	}

	if len(u.Path) > 1 {
		u.Path = strings.TrimRight(u.Path, "/")
	}
	return u.String()
}

var newsStopwords = map[string]bool{
	// English
	"the": true, "an": true, "of": true, "in": true, "on": true, "to": true,
	"for": true, "and": true, "or": true, "is": true, "are": true, "at": true,
	"by": true, "with": true, "from": true, "as": true, "be": true, "it": true,
	"its": true, "that": true, "this": true, "after": true, "over": true,
	// Spanish
	"el": true, "la": true, "los": true, "las": true, "de": true, "del": true,
	"en": true, "un": true, "una": true, "unos": true, "unas": true, "por": true,
	"para": true, "con": true, "sin": true, "que": true, "se": true, "es": true,
	"son": true, "al": true, "lo": true, "su": true, "sus": true,
}

// NormalizeNewsTitle folds case, strips accents and punctuation, and collapses whitespace.
func NormalizeNewsTitle(raw string) string {
	decomposed := norm.NFD.String(strings.ToLower(strings.TrimSpace(raw)))
	var b strings.Builder
	b.Grow(len(decomposed))
	lastSpace := true
	for _, r := range decomposed {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func titleTokenSet(normalized string) map[string]struct{} {
	if normalized == "" {
		return nil
	}
	fields := strings.Fields(normalized)
	filtered := make(map[string]struct{}, len(fields))
	all := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if len([]rune(f)) < 2 {
			continue
		}
		all[f] = struct{}{}
		if !newsStopwords[f] {
			filtered[f] = struct{}{}
		}
	}
	if len(filtered) > 0 {
		return filtered
	}
	return all
}

// NewsTitleSimilarity returns the Jaccard token similarity (0..1) between two normalized titles.
func NewsTitleSimilarity(a, b string) float64 {
	na := NormalizeNewsTitle(a)
	nb := NormalizeNewsTitle(b)
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 1
	}
	sa := titleTokenSet(na)
	sb := titleTokenSet(nb)
	if len(sa) == 0 || len(sb) == 0 {
		return 0
	}
	inter := 0
	for tok := range sa {
		if _, ok := sb[tok]; ok {
			inter++
		}
	}
	union := len(sa) + len(sb) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func isSimilarNewsTitle(normA string, tokensA map[string]struct{}, normB string, tokensB map[string]struct{}, threshold float64) bool {
	if normA == "" || normB == "" {
		return false
	}
	if normA == normB {
		return true
	}
	if len(tokensA) == 0 || len(tokensB) == 0 {
		return false
	}
	inter := 0
	for tok := range tokensA {
		if _, ok := tokensB[tok]; ok {
			inter++
		}
	}
	if inter == 0 {
		return false
	}
	union := len(tokensA) + len(tokensB) - inter
	if float64(inter)/float64(union) >= threshold {
		return true
	}
	minLen := len(tokensA)
	if len(tokensB) < minLen {
		minLen = len(tokensB)
	}
	return minLen >= minOverlapTokens && float64(inter)/float64(minLen) >= overlapSimilarityThreshold
}

func articleRichnessScore(a NewsArticle) int {
	score := 0
	if a.ContentPreview != nil && strings.TrimSpace(*a.ContentPreview) != "" {
		score += 4
	}
	if a.UpdatedAt != nil && !a.UpdatedAt.IsZero() {
		score += 2
	}
	if strings.TrimSpace(a.SourceName) != "" {
		score++
	}
	if !strings.Contains(strings.ToLower(a.URL), "news.google.com/rss/articles") {
		score++
	}
	return score
}

func mergeNewsArticles(existing, candidate NewsArticle) NewsArticle {
	winner, loser := existing, candidate
	if articleRichnessScore(candidate) > articleRichnessScore(existing) {
		winner, loser = candidate, existing
	}
	if (winner.ContentPreview == nil || strings.TrimSpace(*winner.ContentPreview) == "") &&
		loser.ContentPreview != nil && strings.TrimSpace(*loser.ContentPreview) != "" {
		cp := *loser.ContentPreview
		winner.ContentPreview = &cp
	}
	if (winner.UpdatedAt == nil || winner.UpdatedAt.IsZero()) && loser.UpdatedAt != nil && !loser.UpdatedAt.IsZero() {
		t := loser.UpdatedAt.UTC()
		winner.UpdatedAt = &t
	}
	if strings.TrimSpace(winner.SourceName) == "" {
		winner.SourceName = loser.SourceName
	}
	if winner.PublishedAt.IsZero() && !loser.PublishedAt.IsZero() {
		winner.PublishedAt = loser.PublishedAt.UTC()
	}
	return winner
}

// DeduplicateAndSortNews removes invalid entries, deduplicates by canonical URL or title similarity
// (preserving the richest metadata when duplicates merge), and sorts newest-first by PublishedAt.
func DeduplicateAndSortNews(articles []NewsArticle, threshold float64) []NewsArticle {
	if threshold <= 0 || threshold > 1 {
		threshold = DefaultTitleSimilarityThreshold
	}
	type entry struct {
		article   NewsArticle
		canonURL  string
		normTitle string
		tokens    map[string]struct{}
	}
	kept := make([]entry, 0, len(articles))
	byURL := make(map[string]int, len(articles))

	for _, raw := range articles {
		art := raw
		art.Title = strings.TrimSpace(art.Title)
		art.URL = strings.TrimSpace(art.URL)
		art.SourceName = strings.TrimSpace(art.SourceName)
		if art.Title == "" || art.URL == "" {
			continue
		}
		if !art.PublishedAt.IsZero() {
			art.PublishedAt = art.PublishedAt.UTC()
		}
		if art.UpdatedAt != nil {
			if art.UpdatedAt.IsZero() {
				art.UpdatedAt = nil
			} else {
				u := art.UpdatedAt.UTC()
				art.UpdatedAt = &u
			}
		}
		if art.ContentPreview != nil {
			trimmed := strings.TrimSpace(*art.ContentPreview)
			if trimmed == "" {
				art.ContentPreview = nil
			} else {
				art.ContentPreview = &trimmed
			}
		}

		canonURL := CanonicalizeNewsURL(art.URL)
		normTitle := NormalizeNewsTitle(art.Title)
		tokens := titleTokenSet(normTitle)

		matchIdx := -1
		if idx, ok := byURL[canonURL]; ok {
			matchIdx = idx
		} else {
			for i := range kept {
				if isSimilarNewsTitle(kept[i].normTitle, kept[i].tokens, normTitle, tokens, threshold) {
					matchIdx = i
					break
				}
			}
		}

		if matchIdx >= 0 {
			merged := mergeNewsArticles(kept[matchIdx].article, art)
			kept[matchIdx].article = merged
			newCanon := CanonicalizeNewsURL(merged.URL)
			kept[matchIdx].canonURL = newCanon
			kept[matchIdx].normTitle = NormalizeNewsTitle(merged.Title)
			kept[matchIdx].tokens = titleTokenSet(kept[matchIdx].normTitle)
			byURL[canonURL] = matchIdx
			byURL[newCanon] = matchIdx
			continue
		}

		idx := len(kept)
		kept = append(kept, entry{
			article:   art,
			canonURL:  canonURL,
			normTitle: normTitle,
			tokens:    tokens,
		})
		byURL[canonURL] = idx
	}

	out := make([]NewsArticle, len(kept))
	for i := range kept {
		out[i] = kept[i].article
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].PublishedAt.Equal(out[j].PublishedAt) {
			return out[i].PublishedAt.After(out[j].PublishedAt)
		}
		if out[i].Title != out[j].Title {
			return out[i].Title < out[j].Title
		}
		return out[i].URL < out[j].URL
	})
	return out
}

// commonNewsTerms expands common tickers/symbols with light financial context so free news APIs
// match market headlines reliably instead of homonyms (e.g. "Apple" fruit/people or "OP" slang).
var commonNewsTerms = map[string]string{
	// Crypto
	"BTC":   "Bitcoin",
	"ETH":   "Ethereum",
	"SOL":   "Solana",
	"BNB":   "BNB crypto",
	"XRP":   "XRP",
	"ADA":   "Cardano",
	"DOGE":  "Dogecoin",
	"AVAX":  "Avalanche crypto",
	"DOT":   "Polkadot crypto",
	"LINK":  "Chainlink crypto",
	"MATIC": "Polygon crypto",
	"POL":   "Polygon crypto",
	"LTC":   "Litecoin",
	"BCH":   "Bitcoin Cash",
	"UNI":   "Uniswap",
	"ATOM":  "Cosmos crypto",
	"NEAR":  "NEAR Protocol crypto",
	"ARB":   "Arbitrum crypto",
	"OP":    "Optimism crypto",
	"SUI":   "Sui crypto",
	"APT":   "Aptos crypto",
	"TRX":   "Tron crypto",
	"TON":   "Toncoin",
	"HYPE":  "Hyperliquid",
	"XMR":   "Monero",
	"AAVE":  "Aave crypto",
	"USDT":  "Tether USDT",
	"USDC":  "USDC stablecoin",
	"DAI":   "DAI stablecoin",
	// US / global stocks & ETFs
	"AAPL":   "Apple stock",
	"MSFT":   "Microsoft stock",
	"NVDA":   "NVIDIA stock",
	"GOOGL":  "Alphabet stock",
	"GOOG":   "Alphabet stock",
	"AMZN":   "Amazon stock",
	"META":   "Meta stock",
	"TSLA":   "Tesla stock",
	"AMD":    "AMD stock",
	"INTC":   "Intel stock",
	"NFLX":   "Netflix stock",
	"DIS":    "Disney stock",
	"KO":     "Coca-Cola stock",
	"JPM":    "JPMorgan stock",
	"BRK.B":  "Berkshire Hathaway",
	"MELI":   "MercadoLibre",
	"SPY":    "S&P 500",
	"VOO":    "S&P 500",
	"IVV":    "S&P 500",
	"CSPX.L": "S&P 500",
	"QQQ":    "Nasdaq 100",
	// Argentine equities & FX
	"YPF":      "YPF",
	"YPFD":     "YPF",
	"GGAL":     "Grupo Financiero Galicia",
	"BMA":      "Banco Macro",
	"PAMP":     "Pampa Energia",
	"VIST":     "Vista Energy",
	"ALUA":     "Aluar",
	"TXAR":     "Ternium Argentina",
	"ARS":      "Argentine peso",
	"USD_BLUE": "Argentina dollar",
	"USD_MEP":  "Argentina MEP dollar",
	"USD_CCL":  "Argentina CCL dollar",
}

var noisyHoldingPrefixes = []string{
	"CEDEAR ", "CEDEARS ", "ON ", "BONO ", "LETRA ", "LETRAS ", "ACCION ", "ACCIÓN ",
}

var noisyHoldingSuffixes = []string{
	" CEDEAR", " CEDEARS", " ON", " BONO", " LETRA", " ETF",
}

func cleanAssetLabel(raw string) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	upper := strings.ToUpper(s)
	for _, p := range noisyHoldingPrefixes {
		if strings.HasPrefix(upper, p) && len(s) > len(p)+1 {
			s = strings.TrimSpace(s[len(p):])
			upper = strings.ToUpper(s)
			break
		}
	}
	for _, suf := range noisyHoldingSuffixes {
		if strings.HasSuffix(upper, suf) && len(s) > len(suf)+1 {
			s = strings.TrimSpace(s[:len(s)-len(suf)])
			upper = strings.ToUpper(s)
			break
		}
	}
	return s
}

func isShortCode(s string) bool {
	if s == "" || len([]rune(s)) > 6 || strings.Contains(s, " ") {
		return false
	}
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func deriveHoldingQuery(h Holding) AssetNewsQuery {
	out := AssetNewsQuery{
		HoldingName: strings.TrimSpace(h.Name),
		ValueUsd:    h.Value.Amount(),
	}
	if h.Instrument != nil && h.IsMarketPriced() {
		key := h.Instrument.Key()
		out.InstrumentKey = key.String()
		sym := strings.ToUpper(strings.TrimSpace(key.Symbol))
		if alias, ok := commonNewsTerms[sym]; ok {
			out.Query = alias
			return out
		}
		cleanedName := cleanAssetLabel(h.Name)
		query := cleanedName
		if len([]rune(query)) < 2 {
			query = sym
		}
		switch key.Kind {
		case AssetKindArgON:
			if isShortCode(query) {
				query = "obligaciones negociables Argentina"
			} else {
				query = query + " Argentina"
			}
		case AssetKindArgBond:
			if isShortCode(query) {
				query = "Argentina sovereign bonds"
			}
		case AssetKindArgNote:
			if isShortCode(query) {
				query = "LECAP Argentina"
			}
		case AssetKindStock, AssetKindCEDEAR:
			if isShortCode(query) {
				query = query + " stock"
			}
		}
		out.Query = query
		return out
	}
	out.Query = cleanAssetLabel(h.Name)
	return out
}

// BuildPortfolioNewsQueries derives deduplicated search queries from any of a user's holdings
// (both MARKET and MANUAL), prioritizing highest USD value positions up to maxAssets.
func BuildPortfolioNewsQueries(holdings []Holding, maxAssets int) []AssetNewsQuery {
	if maxAssets <= 0 {
		maxAssets = DefaultPortfolioNewsAssets
	}
	if maxAssets > MaxPortfolioNewsAssets {
		maxAssets = MaxPortfolioNewsAssets
	}
	sorted := make([]Holding, len(holdings))
	copy(sorted, holdings)
	sort.SliceStable(sorted, func(i, j int) bool {
		if !sorted[i].Value.Amount().Equal(sorted[j].Value.Amount()) {
			return sorted[i].Value.Amount().GreaterThan(sorted[j].Value.Amount())
		}
		if sorted[i].Name != sorted[j].Name {
			return sorted[i].Name < sorted[j].Name
		}
		return sorted[i].CreatedAt.Before(sorted[j].CreatedAt)
	})

	seen := make(map[string]bool, len(sorted))
	queries := make([]AssetNewsQuery, 0, min(len(sorted), maxAssets))
	for _, h := range sorted {
		q := deriveHoldingQuery(h)
		valid, err := ValidateNewsQuery(q.Query)
		if err != nil {
			continue
		}
		q.Query = valid
		dedupeKey := NormalizeNewsTitle(valid)
		if dedupeKey == "" || seen[dedupeKey] {
			continue
		}
		seen[dedupeKey] = true
		queries = append(queries, q)
		if len(queries) >= maxAssets {
			break
		}
	}
	return queries
}
