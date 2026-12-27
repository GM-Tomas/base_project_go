package mcp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	appErrors "github.com/GM-Tomas/base_project_go/internal/errors"
	"github.com/GM-Tomas/base_project_go/internal/infrastructure/adapter/inbound/http/middleware"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

// MaxBodyBytes bounds incoming MCP JSON-RPC payloads (1 MiB: ample for batch portfolio imports while
// bounded well within Vercel's 4.5 MB function limit).
const MaxBodyBytes = 1 << 20

const serverInstructions = `BASE Wealth Management tracks a user's personal balance sheet (assets, debts, ledger movements, net worth history, and compound growth projections). All monetary values are in USD with 2-decimal precision.

Guidelines:
- Call get_portfolio_overview (or read wealth://overview) first to see current holdings, debts, asset classes, platforms, and their IDs before updating or recording movements.
- Platforms appear automatically from holdings (matched case-insensitively) and disappear when their last holding is removed.
- Live-priced (MARKET) holdings: Whenever the user adds a tradable asset by quantity (crypto like BTC/ETH/SOL, US or global stocks/ETFs like NVDA/AAPL/SPY/CSPX.L, Argentine CEDEARs, Argentine corporate bonds/ONs as ARG_ON, sovereign bonds as ARG_BOND, Treasury notes/LECAPs as ARG_NOTE, BYMA stocks as ARG_STOCK, or Argentine peso cash as FX/ARS), pass pricingMode="MARKET", quantity, and instrument={kind, symbol} in create_holdings or update_holding. The API fetches near-real-time prices and Argentine FX rates automatically (no need to provide valueUsd). Pass raw nominal quantities for ARG_ON/ARG_BOND/ARG_NOTE (the API divides by 100 nominal units automatically).
- Manual holdings: Use pricingMode="MANUAL" with valueUsd for fixed/non-market positions (real estate, plain USD bank balances, private assets).
- Editing a holding's valueUsd or quantity records a ledger movement in the same transaction: valueChangeReason chooses MARKET (gain/loss, default), CASH_FLOW (deposit/withdrawal), or CORRECTION (adjustment).
- Editing a debt's balanceUsd records a ledger movement: balanceChangeReason chooses CORRECTION (default), PAYMENT, CHARGE, or INTEREST.
- Use create_holdings with dryRun=true to preview batch asset imports (e.g. from statements or screenshots) before committing.
- News (on-demand only): Call get_portfolio_news or search_news ONLY when the user specifically asks for news, headlines, or recent market developments related to their assets or a topic. Do NOT call news tools automatically during routine balance-sheet, valuation, or movement queries. Both default to google_news (fast, keyless); pass providers=['all'] or a custom subset (google_news_ar, yahoo_finance, finnhub, marketaux, alphavantage, gnews, guardian, gdelt, alpaca) only when the user asks to expand across more sources.`

// Dependencies groups the inbound ports exposed over the Model Context Protocol.
type Dependencies struct {
	Wealth       inbound.WealthUseCase
	Holdings     inbound.HoldingUseCase
	Debts        inbound.DebtUseCase
	Movements    inbound.MovementUseCase
	Platforms    inbound.PlatformUseCase
	AssetClasses inbound.AssetClassUseCase
	Snapshots    inbound.SnapshotUseCase
	Projections  inbound.ProjectionUseCase
	Preferences  inbound.PreferencesUseCase
	Market       inbound.MarketUseCase
	News         inbound.NewsUseCase
}

// NewServer builds the application's MCP server with all domain tools, resources, and prompts registered
// once at startup (zero per-request schema reflection).Caller identity is read from context per invocation.
func NewServer(deps Dependencies) *sdkmcp.Server {
	server := sdkmcp.NewServer(&sdkmcp.Implementation{
		Name:    "base-wealth",
		Title:   "BASE Wealth Management",
		Version: "1.0.0",
	}, &sdkmcp.ServerOptions{
		Instructions: serverInstructions,
	})

	registerTools(server, deps)
	if deps.Market != nil {
		registerMarketTools(server, deps)
	}
	if deps.News != nil {
		registerNewsTools(server, deps)
	}
	registerResourcesAndPrompts(server, deps)

	return server
}

// NewHTTPHandler serves the MCP server over stateless Streamable HTTP with direct application/json
// responses: every request is self-contained, holds no SSE stream open, and scales horizontally on Vercel.
func NewHTTPHandler(server *sdkmcp.Server) http.Handler {
	return sdkmcp.NewStreamableHTTPHandler(func(*http.Request) *sdkmcp.Server {
		return server
	}, &sdkmcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		PropagateRequestCancellation: true,
		MaxRequestBodyBytes:          MaxBodyBytes,
	})
}

func requireUser(ctx context.Context) (model.UserId, error) {
	userId, err := middleware.GetUserFromContext(ctx)
	if err != nil {
		return model.UserId{}, errors.New("unauthorized: missing authenticated user")
	}
	return userId, nil
}

// toolError translates domain and application errors into actionable messages for AI agents while redacting
// unexpected infrastructure errors behind the request's traceId.
func toolError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}

	switch e := err.(type) {
	case appErrors.ResourceNotFoundError:
		return errors.New(e.Message)
	case appErrors.DuplicateResourceError:
		return errors.New(e.Message)
	case appErrors.ResourceInUseError:
		return errors.New(e.Message)
	case appErrors.ConflictError:
		return fmt.Errorf("[%s] %s", e.Slug, e.Message)
	case appErrors.LimitExceededError:
		return errors.New(e.Message)
	case appErrors.InsufficientBalanceError:
		return errors.New(e.Message)
	case appErrors.NotRevertibleError:
		return errors.New(e.Message)
	case appErrors.TransactionsUnavailableError:
		log.Printf("mcp: transactions unavailable [traceId=%s]: %v", middleware.GetTraceID(ctx), e)
		return errors.New(e.Message)
	case appErrors.MarketDataUnavailableError:
		log.Printf("mcp: market data unavailable [traceId=%s]: %v", middleware.GetTraceID(ctx), e)
		return errors.New(e.Message)
	case appErrors.ValidationErrors:
		parts := make([]string, len(e.Errors))
		for i, fe := range e.Errors {
			parts[i] = fe.Field + ": " + fe.Message
		}
		return errors.New(strings.Join(parts, "; "))
	default:
		if isDomainValidationError(err) {
			return errors.New(err.Error())
		}
		traceID := middleware.GetTraceID(ctx)
		log.Printf("mcp: unhandled error [traceId=%s]: %v", traceID, err)
		if traceID != "" {
			return fmt.Errorf("an unexpected internal error occurred (traceId=%s)", traceID)
		}
		return errors.New("an unexpected internal error occurred")
	}
}

func isDomainValidationError(err error) bool {
	for _, target := range []error{
		model.ErrBlankLabel,
		model.ErrLabelTooLong,
		model.ErrNegativeMoney,
		model.ErrNonFiniteMoney,
		model.ErrInvalidUUID,
		model.ErrYearsOutOfRange,
		model.ErrYieldOutOfRange,
		model.ErrTooManyMilestones,
		model.ErrUnknownMovementKind,
		model.ErrNonPositiveAmount,
		model.ErrFeeExceedsAmount,
		model.ErrOccurredAtOutOfRange,
		model.ErrUnknownValueChangeReason,
		model.ErrUnknownDebtKind,
		model.ErrInterestRateOutOfRange,
		model.ErrDueDayOutOfRange,
		model.ErrUnknownBalanceChangeReason,
		model.ErrPaymentRaisesBalance,
		model.ErrChargeLowersBalance,
		model.ErrExpectedReturnOutOfRange,
		model.ErrInflationOutOfRange,
		model.ErrContributionGrowthOutOfRange,
		model.ErrUnknownYieldMode,
		model.ErrContributionOutOfRange,
		model.ErrCustomYieldOutOfRange,
		model.ErrMilestoneOutOfRange,
		model.ErrInvalidColor,
		model.ErrInvalidAvatarText,
		model.ErrCapturedAtOutOfRange,
		model.ErrSnapshotPartsMismatch,
		model.ErrSnapshotPartsIncomplete,
		model.ErrUnknownAutoSnapshot,
		model.ErrUnknownStartView,
		model.ErrUnknownHistoryPeriod,
		model.ErrUnknownLanguage,
		model.ErrUnknownPricingMode,
		model.ErrUnknownAssetKind,
		model.ErrUnknownFXRateType,
		model.ErrUnknownArsFxRatePref,
		model.ErrInvalidSymbol,
		model.ErrInvalidQuoteCurrency,
		model.ErrInvalidPricingUnit,
		model.ErrInvalidQuantity,
		model.ErrInstrumentRequired,
		model.ErrQuantityRequired,
		model.ErrInvalidInstrumentKey,
		model.ErrInvalidNewsQuery,
		model.ErrInvalidNewsLimit,
		model.ErrInvalidNewsProvider,
		model.ErrInvalidMaxAssets,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}
