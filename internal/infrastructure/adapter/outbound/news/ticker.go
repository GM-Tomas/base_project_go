package news

import (
	"strings"
	"unicode"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
)

var queryToInstrument = map[string]model.InstrumentKey{
	"bitcoin":                   {Kind: model.AssetKindCrypto, Symbol: "BTC"},
	"ethereum":                  {Kind: model.AssetKindCrypto, Symbol: "ETH"},
	"solana":                    {Kind: model.AssetKindCrypto, Symbol: "SOL"},
	"cardano":                   {Kind: model.AssetKindCrypto, Symbol: "ADA"},
	"dogecoin":                  {Kind: model.AssetKindCrypto, Symbol: "DOGE"},
	"xrp":                       {Kind: model.AssetKindCrypto, Symbol: "XRP"},
	"litecoin":                  {Kind: model.AssetKindCrypto, Symbol: "LTC"},
	"bnb crypto":                {Kind: model.AssetKindCrypto, Symbol: "BNB"},
	"avalanche crypto":          {Kind: model.AssetKindCrypto, Symbol: "AVAX"},
	"polkadot crypto":           {Kind: model.AssetKindCrypto, Symbol: "DOT"},
	"chainlink crypto":          {Kind: model.AssetKindCrypto, Symbol: "LINK"},
	"polygon crypto":            {Kind: model.AssetKindCrypto, Symbol: "POL"},
	"cosmos crypto":             {Kind: model.AssetKindCrypto, Symbol: "ATOM"},
	"arbitrum crypto":           {Kind: model.AssetKindCrypto, Symbol: "ARB"},
	"optimism crypto":           {Kind: model.AssetKindCrypto, Symbol: "OP"},
	"apple stock":               {Kind: model.AssetKindStock, Symbol: "AAPL"},
	"apple":                     {Kind: model.AssetKindStock, Symbol: "AAPL"},
	"microsoft stock":           {Kind: model.AssetKindStock, Symbol: "MSFT"},
	"microsoft":                 {Kind: model.AssetKindStock, Symbol: "MSFT"},
	"nvidia stock":              {Kind: model.AssetKindStock, Symbol: "NVDA"},
	"nvidia":                    {Kind: model.AssetKindStock, Symbol: "NVDA"},
	"alphabet stock":            {Kind: model.AssetKindStock, Symbol: "GOOGL"},
	"google":                    {Kind: model.AssetKindStock, Symbol: "GOOGL"},
	"amazon stock":              {Kind: model.AssetKindStock, Symbol: "AMZN"},
	"amazon":                    {Kind: model.AssetKindStock, Symbol: "AMZN"},
	"meta stock":                {Kind: model.AssetKindStock, Symbol: "META"},
	"tesla stock":               {Kind: model.AssetKindStock, Symbol: "TSLA"},
	"tesla":                     {Kind: model.AssetKindStock, Symbol: "TSLA"},
	"amd stock":                 {Kind: model.AssetKindStock, Symbol: "AMD"},
	"intel stock":               {Kind: model.AssetKindStock, Symbol: "INTC"},
	"netflix stock":             {Kind: model.AssetKindStock, Symbol: "NFLX"},
	"disney stock":              {Kind: model.AssetKindStock, Symbol: "DIS"},
	"coca-cola stock":           {Kind: model.AssetKindStock, Symbol: "KO"},
	"jpmorgan stock":            {Kind: model.AssetKindStock, Symbol: "JPM"},
	"berkshire hathaway":        {Kind: model.AssetKindStock, Symbol: "BRK-B"},
	"mercadolibre":              {Kind: model.AssetKindStock, Symbol: "MELI"},
	"mercado libre":             {Kind: model.AssetKindStock, Symbol: "MELI"},
	"s&p 500":                   {Kind: model.AssetKindStock, Symbol: "SPY"},
	"nasdaq 100":                {Kind: model.AssetKindStock, Symbol: "QQQ"},
	"ypf":                       {Kind: model.AssetKindStock, Symbol: "YPF"},
	"grupo financiero galicia":  {Kind: model.AssetKindStock, Symbol: "GGAL"},
	"banco macro":               {Kind: model.AssetKindStock, Symbol: "BMA"},
	"pampa energia":             {Kind: model.AssetKindStock, Symbol: "PAM"},
	"vista energy":              {Kind: model.AssetKindStock, Symbol: "VIST"},
	"argentine peso":            {Kind: model.AssetKindFX, Symbol: "ARS"},
}

var knownCryptoSymbols = map[string]bool{
	"BTC": true, "ETH": true, "SOL": true, "ADA": true, "DOGE": true,
	"XRP": true, "BNB": true, "AVAX": true, "DOT": true, "LINK": true,
	"MATIC": true, "POL": true, "LTC": true, "BCH": true, "UNI": true,
	"ATOM": true, "NEAR": true, "ARB": true, "OP": true, "SUI": true,
	"APT": true, "TRX": true, "TON": true, "HYPE": true, "XMR": true,
	"AAVE": true,
}

func resolveNewsInstrument(req outbound.NewsFetchRequest) (model.InstrumentKey, bool) {
	if raw := strings.TrimSpace(req.InstrumentKey); raw != "" {
		if key, err := model.ParseInstrumentKey(raw); err == nil {
			return key, true
		}
	}
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return model.InstrumentKey{}, false
	}
	if key, ok := queryToInstrument[strings.ToLower(q)]; ok {
		return key, true
	}
	if looksLikeBareTicker(q) {
		sym := strings.ToUpper(q)
		if knownCryptoSymbols[sym] {
			return model.InstrumentKey{Kind: model.AssetKindCrypto, Symbol: sym}, true
		}
		return model.InstrumentKey{Kind: model.AssetKindStock, Symbol: sym}, true
	}
	return model.InstrumentKey{}, false
}

func looksLikeBareTicker(s string) bool {
	if len(s) == 0 || len(s) > 7 {
		return false
	}
	for _, r := range s {
		if !unicode.IsUpper(r) && !unicode.IsDigit(r) && r != '.' && r != '-' {
			return false
		}
	}
	return true
}

func yahooSymbol(key model.InstrumentKey) (string, bool) {
	sym := strings.ToUpper(strings.TrimSpace(key.Symbol))
	switch key.Kind {
	case model.AssetKindCrypto:
		return sym + "-USD", true
	case model.AssetKindStock, model.AssetKindCEDEAR, model.AssetKindArgStock:
		return strings.ReplaceAll(sym, ".", "-"), true
	case model.AssetKindFX:
		if sym == "ARS" {
			return "ARS=X", true
		}
		return "", false
	default:
		return "", false
	}
}
