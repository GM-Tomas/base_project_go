package config

import (
	"os"
	"strings"
)

// Supabase is only the identity provider (JWT issuer); all data lives in MongoDB.
type Config struct {
	Port                string
	MongoDBURI          string
	MongoDBName         string
	AllowedOrigins      []string
	DefaultAssetClasses []string
	LiquidAssetClasses  []string
	AuthAudience        string
	JWKSetURI           string
	AuthIssuer          string
	// MCPPublicURL pins the public base URL advertised in RFC 9728 OAuth metadata (derived from request Host when empty).
	MCPPublicURL string
	// MCPAllowedClientIDs restricts /mcp to tokens carrying one of these OAuth 2.1 client_id claims when non-empty.
	MCPAllowedClientIDs []string
	DevUserID           string // non-empty: requests WITHOUT a token act as this user (tokens are still verified); never honored on Vercel
	DocsPassword        string // non-empty puts Swagger/OpenAPI behind basic auth (user "docs")
	HideDocs            bool   // on Vercel without DOCS_PASSWORD the docs aren't served at all
	// Optional market data API keys: all public providers (Binance, DolarAPI, CriptoYa, Data912, BYMA, Yahoo)
	// work without any keys; setting Alpaca or CoinGecko Demo keys unlocks higher limits and IEX batch snapshots.
	AlpacaAPIKey    string
	AlpacaAPISecret string
	CoinGeckoAPIKey string
	// Optional free news provider API keys: Google News RSS (global & AR), Yahoo Finance RSS, and GDELT
	// work without keys; setting any of these (or reusing ALPACA_API_KEY/SECRET) unlocks extra providers.
	GuardianAPIKey     string
	FinnhubAPIKey      string
	MarketauxAPIKey    string
	AlphaVantageAPIKey string
	GNewsAPIKey        string
	// Preview is a Vercel preview deployment. The project's MONGODB_URI reaches previews too, so a preview
	// never connects to the database (see app.BuildApp); app previews run on demo data in the browser.
	Preview bool
}

func LoadConfig() Config {
	supabaseURL := strings.TrimRight(getEnv("SUPABASE_URL", "https://rhzumppfruperaivykhe.supabase.co"), "/")

	return Config{
		Port: getEnv("PORT", "8080"),
		// Local default matches compose.yaml: a single-node replica set, reached directly (its member is
		// "localhost:27017" from inside the container too).
		MongoDBURI:  getEnv("MONGODB_URI", "mongodb://localhost:27017/?directConnection=true"),
		MongoDBName: getEnv("MONGODB_DATABASE", "base_wealth"),
		// Never "*.vercel.app": anyone can deploy there. FRONTEND_ORIGIN overrides (e.g. a custom domain).
		AllowedOrigins:      splitList(getEnv("FRONTEND_ORIGIN", "http://localhost:3000,http://127.0.0.1:3000,https://base-project-fe.vercel.app")),
		DefaultAssetClasses: splitList(getEnv("WEALTH_DEFAULT_ASSET_CLASSES", "Cash,Fixed Income,Index Fund,Equity,Crypto")),
		LiquidAssetClasses:  splitList(getEnv("WEALTH_LIQUID_ASSET_CLASSES", "Cash,Equity,Crypto,Index Fund")),
		AuthAudience:        getEnv("SUPABASE_AUDIENCE", "authenticated"),
		JWKSetURI:           getEnv("SUPABASE_JWKS_URI", supabaseURL+"/auth/v1/.well-known/jwks.json"),
		AuthIssuer:          getEnv("SUPABASE_ISSUER", supabaseURL+"/auth/v1"),
		MCPPublicURL:        strings.TrimRight(strings.TrimSpace(os.Getenv("MCP_PUBLIC_URL")), "/"),
		MCPAllowedClientIDs: splitList(os.Getenv("MCP_OAUTH_CLIENT_IDS")),
		DevUserID:           devUserID(),
		DocsPassword:        os.Getenv("DOCS_PASSWORD"),
		HideDocs:            os.Getenv("VERCEL") != "" && os.Getenv("DOCS_PASSWORD") == "",
		AlpacaAPIKey:        strings.TrimSpace(os.Getenv("ALPACA_API_KEY")),
		AlpacaAPISecret:     strings.TrimSpace(os.Getenv("ALPACA_API_SECRET")),
		CoinGeckoAPIKey:     strings.TrimSpace(os.Getenv("COINGECKO_API_KEY")),
		GuardianAPIKey:      strings.TrimSpace(os.Getenv("GUARDIAN_API_KEY")),
		FinnhubAPIKey:       strings.TrimSpace(os.Getenv("FINNHUB_API_KEY")),
		MarketauxAPIKey:     strings.TrimSpace(os.Getenv("MARKETAUX_API_KEY")),
		AlphaVantageAPIKey:  strings.TrimSpace(os.Getenv("ALPHA_VANTAGE_API_KEY")),
		GNewsAPIKey:         strings.TrimSpace(os.Getenv("GNEWS_API_KEY")),
		Preview:             os.Getenv("VERCEL") != "" && vercelTarget() == "preview",
	}
}

// vercelTarget is the Vercel environment a deployment belongs to: production, preview, or the name of a
// custom environment (which VERCEL_ENV reports as "preview", so it's only the fallback).
func vercelTarget() string {
	if target := os.Getenv("VERCEL_TARGET_ENV"); target != "" {
		return target
	}
	return os.Getenv("VERCEL_ENV")
}

// devUserID is ignored when VERCEL is set (Vercel injects it into every deployment), so a stray
// AUTH_DEV_USER_ID in the project settings can't switch off auth in production.
func devUserID() string {
	if os.Getenv("VERCEL") != "" {
		return ""
	}
	return os.Getenv("AUTH_DEV_USER_ID")
}

func splitList(raw string) []string {
	var out []string
	for _, item := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func getEnv(key, defaultVal string) string {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		return val
	}
	return defaultVal
}
