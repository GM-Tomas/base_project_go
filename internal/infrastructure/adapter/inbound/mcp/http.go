package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http/middleware"
	"github.com/go-chi/cors"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
)

const (
	WellKnownProtectedResourcePath    = "/.well-known/oauth-protected-resource"
	WellKnownMCPProtectedResourcePath = "/.well-known/oauth-protected-resource/mcp"
)

// CorsMiddleware allows cross-origin MCP clients (web assistants, MCP Inspector) to discover OAuth
// metadata and invoke /mcp with explicit Bearer tokens. Ambient browser credentials remain disabled.
func CorsMiddleware() func(http.Handler) http.Handler {
	return cors.Handler(cors.Options{
		AllowedOrigins: []string{"*"},
		AllowedMethods: []string{"GET", "POST", "DELETE", "OPTIONS"},
		AllowedHeaders: []string{
			"Accept",
			"Authorization",
			"Content-Type",
			"Last-Event-ID",
			"Mcp-Method",
			"Mcp-Name",
			"MCP-Protocol-Version",
			"Mcp-Session-Id",
			"X-Request-Id",
		},
		ExposedHeaders:   []string{"Mcp-Session-Id", "WWW-Authenticate", "X-Request-Id"},
		AllowCredentials: false,
		MaxAge:           3600,
	})
}

// ProtectedResourceHandler serves RFC 9728 OAuth 2.0 Protected Resource Metadata pointing MCP clients
// (ChatGPT, Claude, Gemini, Antigravity, Claude Code, Codex) to the configured Supabase OAuth 2.1 issuer.
func ProtectedResourceHandler(authIssuer, publicURL string) http.HandlerFunc {
	pinned := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	return func(w http.ResponseWriter, r *http.Request) {
		origin := resolveOrigin(r, pinned)
		meta := oauthex.ProtectedResourceMetadata{
			Resource:               origin + "/mcp",
			ScopesSupported:        []string{"openid", "email", "profile"},
			BearerMethodsSupported: []string{"header"},
			ResourceName:           "BASE Wealth Management",
		}
		if issuer := strings.TrimSpace(authIssuer); issuer != "" {
			meta.AuthorizationServers = []string{issuer}
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(meta)
	}
}

// AuthMiddleware verifies the caller's Bearer JWT (or applies dev mode when configured) and attaches an
// RFC 9728 WWW-Authenticate discovery challenge on 401 responses so MCP clients auto-discover OAuth 2.1.
func AuthMiddleware(validator middleware.JWTValidator, publicURL string) func(http.Handler) http.Handler {
	pinned := strings.TrimRight(strings.TrimSpace(publicURL), "/")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			metadataURL := resolveOrigin(r, pinned) + WellKnownMCPProtectedResourcePath

			var tokenStr string
			if header := r.Header.Get("Authorization"); header != "" {
				scheme, credentials, _ := strings.Cut(header, " ")
				switch {
				case strings.EqualFold(scheme, "Bearer") && strings.TrimSpace(credentials) != "":
					tokenStr = strings.TrimSpace(credentials)
				case strings.EqualFold(scheme, "Basic"):
					// Browser basic-auth credentials from /docs are ignored rather than rejected as malformed Bearer.
				default:
					w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata=%q, error="invalid_request"`, metadataURL))
					middleware.WriteUnauthorized(w, r, "Missing or invalid access token")
					return
				}
			}

			userId, err := validator.ValidateToken(r.Context(), tokenStr)
			switch {
			case err == nil:
				next.ServeHTTP(w, r.WithContext(middleware.WithUser(r.Context(), userId)))
			case r.Context().Err() != nil:
				w.WriteHeader(499)
			case errors.Is(err, middleware.ErrMissingToken):
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata=%q`, metadataURL))
				middleware.WriteUnauthorized(w, r, "Missing or invalid access token")
			case errors.Is(err, middleware.ErrSigningKeysUnavailable):
				log.Printf("mcp auth: can't verify token [traceId=%s]: %v", middleware.GetTraceID(r.Context()), err)
				middleware.WriteProblem(w, r, http.StatusServiceUnavailable, "auth-unavailable", "Service Unavailable",
					"Your sign-in can't be verified right now. Please try again shortly.", nil)
			default:
				log.Printf("mcp auth: rejected token [traceId=%s]: %v", middleware.GetTraceID(r.Context()), err)
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(
					`Bearer resource_metadata=%q, error="invalid_token", error_description="Missing or invalid access token"`,
					metadataURL,
				))
				middleware.WriteUnauthorized(w, r, "Missing or invalid access token")
			}
		})
	}
}

func resolveOrigin(r *http.Request, pinned string) string {
	if pinned != "" {
		return pinned
	}
	return requestOrigin(r)
}

func requestOrigin(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		// Use the right-most proxy entry (set by Vercel's edge) when multiple are present.
		last := proto
		if idx := strings.LastIndex(proto, ","); idx >= 0 {
			last = proto[idx+1:]
		}
		if strings.EqualFold(strings.TrimSpace(last), "https") {
			scheme = "https"
		}
	}

	host := sanitizeHost(r.Host)
	return scheme + "://" + host
}

func sanitizeHost(raw string) string {
	host := strings.TrimSpace(raw)
	if host == "" {
		return "localhost"
	}
	for i := 0; i < len(host); i++ {
		c := host[i]
		valid := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '-' || c == ':' || c == '[' || c == ']'
		if !valid {
			return "localhost"
		}
	}
	return host
}
