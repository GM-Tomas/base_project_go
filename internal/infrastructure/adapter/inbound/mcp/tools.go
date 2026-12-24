package mcp

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	domainService "github.com/GM-Tomas/base_project_go/internal/domain/service"
	appErrors "github.com/GM-Tomas/base_project_go/internal/errors"
	"github.com/GM-Tomas/base_project_go/internal/parallel"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"
)

func boolPtr(v bool) *bool { return &v }

func readOnlyTool(title string) *sdkmcp.ToolAnnotations {
	return &sdkmcp.ToolAnnotations{
		Title:         title,
		ReadOnlyHint:  true,
		OpenWorldHint: boolPtr(false),
	}
}

func writeTool(title string, idempotent bool) *sdkmcp.ToolAnnotations {
	return &sdkmcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: boolPtr(false),
		IdempotentHint:  idempotent,
		OpenWorldHint:   boolPtr(false),
	}
}

func destructiveTool(title string) *sdkmcp.ToolAnnotations {
	return &sdkmcp.ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    false,
		DestructiveHint: boolPtr(true),
		IdempotentHint:  false,
		OpenWorldHint:   boolPtr(false),
	}
}

type EmptyInput struct{}

type ByIDInput struct {
	Id string `json:"id" jsonschema:"UUID identifier of the target record."`
}

type DeletedOutput struct {
	DeletedId string `json:"deletedId"`
}

// --- Portfolio Overview ---

type PortfolioOverviewOutput struct {
	Summary      dto.WealthSummaryResponse         `json:"summary"`
	Holdings     []dto.HoldingResponse             `json:"holdings"`
	Debts        []dto.DebtResponse                `json:"debts"`
	AssetClasses dto.AvailableAssetClassesResponse `json:"assetClasses"`
	Platforms    []dto.PlatformResponse            `json:"platforms"`
}

func loadPortfolioOverview(ctx context.Context, deps Dependencies, userId model.UserId) (PortfolioOverviewOutput, error) {
	var (
		summary   dto.WealthSummaryResponse
		holdings  []model.Holding
		debts     []inbound.DebtView
		classes   inbound.AvailableAssetClasses
		platforms []model.Platform
	)
	err := parallel.Run(ctx,
		func(ctx context.Context) (err error) {
			summary, err = deps.Wealth.GetSummary(ctx, userId)
			return err
		},
		func(ctx context.Context) (err error) {
			holdings, err = deps.Holdings.GetAllHoldings(ctx, userId)
			return err
		},
		func(ctx context.Context) (err error) {
			debts, err = deps.Debts.GetDebts(ctx, userId)
			return err
		},
		func(ctx context.Context) (err error) {
			classes, err = deps.AssetClasses.GetAvailableAssetClasses(ctx, userId)
			return err
		},
		func(ctx context.Context) (err error) {
			platforms, err = deps.Platforms.GetAllPlatforms(ctx, userId)
			return err
		},
	)
	if err != nil {
		return PortfolioOverviewOutput{}, err
	}

	holdingDTOs := make([]dto.HoldingResponse, len(holdings))
	for i, h := range holdings {
		holdingDTOs[i] = toHoldingResponse(h)
	}
	debtDTOs := make([]dto.DebtResponse, len(debts))
	for i, d := range debts {
		debtDTOs[i] = toDebtResponse(d)
	}
	platformDTOs := make([]dto.PlatformResponse, len(platforms))
	for i, p := range platforms {
		platformDTOs[i] = toPlatformResponse(p)
	}

	return PortfolioOverviewOutput{
		Summary:      summary,
		Holdings:     holdingDTOs,
		Debts:        debtDTOs,
		AssetClasses: toAvailableAssetClassesResponse(classes),
		Platforms:    platformDTOs,
	}, nil
}

// --- Holdings ---

type ListHoldingsInput struct {
	Platform   string `json:"platform,omitempty" jsonschema:"Optional platform name filter (matched case-insensitively)."`
	AssetClass string `json:"assetClass,omitempty" jsonschema:"Optional asset class name filter (matched case-insensitively)."`
}

type HoldingsListOutput struct {
	Items    []dto.HoldingResponse `json:"items"`
	Count    int                   `json:"count"`
	TotalUsd float64               `json:"totalUsd"`
}

type InstrumentInput struct {
	Kind          string  `json:"kind" jsonschema:"Asset market type: CRYPTO (BTC, ETH, SOL, USDT), STOCK (US or international equities/ETFs like NVDA, AAPL, SPY, CSPX.L), CEDEAR (BYMA CEDEARs like AAPL, MELI, SPY), ARG_ON (Argentine corporate bonds/ONs like AEC3D, YMCQO; priced per 100 nominal units), ARG_BOND (Argentine sovereign bonds like AL30, AL30D, GD30D; per 100 nominal units), ARG_NOTE (Argentine Treasury notes/LECAPs; per 100 nominal units), ARG_STOCK (BYMA local equities like GGAL, YPFD), or FX (ARS cash converted at Argentine dollar rate, or USD)."`
	Symbol        string  `json:"symbol" jsonschema:"Ticker symbol in uppercase (e.g. BTC, AAPL, AEC3D, AL30D, NVDA, CSPX.L, ARS)."`
	QuoteCurrency string  `json:"quoteCurrency,omitempty" jsonschema:"Optional quote currency override: USD or ARS (inferred automatically when omitted)."`
	PricingUnit   int     `json:"pricingUnit,omitempty" jsonschema:"Optional nominal pricing unit: 1 or 100 (defaults to 100 for ARG_ON, ARG_BOND, ARG_NOTE; 1 for all others)."`
	FxRate        *string `json:"fxRate,omitempty" jsonschema:"Optional per-holding ARS->USD rate override: MEP, CCL, BLUE, OFICIAL, or CRIPTO."`
}

type CreateHoldingItem struct {
	Name              string           `json:"name" jsonschema:"Asset or account position name (e.g. S&P 500 ETF, Bitcoin, ON YPF AEC3D, Checking USD)."`
	AssetClass        string           `json:"assetClass" jsonschema:"Asset class name (e.g. Cash, Fixed Income, Index Fund, Equity, Crypto, or a custom class)."`
	Platform          string           `json:"platform" jsonschema:"Platform, broker, bank, or wallet name (e.g. Interactive Brokers, Binance, PPI, IOL, Balanz, Mercado Pago)."`
	ValueUsd          float64          `json:"valueUsd,omitempty" jsonschema:"Current position value in USD (>= 0). Required for MANUAL holdings; omit (or pass optional fallback) for MARKET holdings whose value is computed live."`
	PricingMode       string           `json:"pricingMode,omitempty" jsonschema:"MANUAL (default fixed valueUsd) or MARKET (near-real-time value computed from quantity and instrument). Auto-set to MARKET when both quantity and instrument are provided."`
	Quantity          *float64         `json:"quantity,omitempty" jsonschema:"Number of units held (required for MARKET holdings; up to 8 decimals; raw nominal units for Argentine bonds/ONs)."`
	Instrument        *InstrumentInput `json:"instrument,omitempty" jsonschema:"Market instrument metadata (required for MARKET holdings)."`
	ExpectedReturnPct *float64         `json:"expectedReturnPct,omitempty" jsonschema:"Optional expected annual return percentage (-100 to 100)."`
}

type CreateHoldingsInput struct {
	Items  []CreateHoldingItem `json:"items" jsonschema:"One or more holdings to create (1 to 100 items)."`
	DryRun bool                `json:"dryRun,omitempty" jsonschema:"When true, validates all items and quota and returns the preview total (valuing MARKET items live) without writing to the database."`
}

type CreateHoldingsOutput struct {
	DryRun        bool                  `json:"dryRun"`
	Created       []dto.HoldingResponse `json:"created"`
	Count         int                   `json:"count"`
	AddedValueUsd float64               `json:"addedValueUsd"`
}

type UpdateHoldingInput struct {
	Id                  string           `json:"id" jsonschema:"Holding UUID to update."`
	Name                *string          `json:"name,omitempty" jsonschema:"New holding name."`
	AssetClass          *string          `json:"assetClass,omitempty" jsonschema:"New asset class name."`
	Platform            *string          `json:"platform,omitempty" jsonschema:"New platform name."`
	ValueUsd            *float64         `json:"valueUsd,omitempty" jsonschema:"New USD value (>= 0). Changing value records a ledger movement."`
	PricingMode         *string          `json:"pricingMode,omitempty" jsonschema:"Switch pricing mode: MANUAL or MARKET."`
	Quantity            *float64         `json:"quantity,omitempty" jsonschema:"New unit count for a MARKET holding (recalculates live USD value and logs a movement)."`
	Instrument          *InstrumentInput `json:"instrument,omitempty" jsonschema:"New or updated market instrument metadata for a MARKET holding."`
	ValueChangeReason   string           `json:"valueChangeReason,omitempty" jsonschema:"Why valueUsd/quantity changed: MARKET (gain/loss, default), CASH_FLOW (deposit/withdrawal), or CORRECTION (adjustment)."`
	OccurredAt          string           `json:"occurredAt,omitempty" jsonschema:"When the value change happened: YYYY-MM-DD or RFC 3339 timestamp (defaults to now)."`
	Note                string           `json:"note,omitempty" jsonschema:"Optional note attached to the recorded value-change movement."`
	ExpectedReturnPct   *float64         `json:"expectedReturnPct,omitempty" jsonschema:"Expected annual return percentage (-100 to 100)."`
	ClearExpectedReturn bool             `json:"clearExpectedReturn,omitempty" jsonschema:"Set true to clear expectedReturnPct so the holding inherits its asset class default."`
}

type ExpectedReturnInput struct {
	HoldingId         string   `json:"holdingId" jsonschema:"Holding UUID."`
	ExpectedReturnPct *float64 `json:"expectedReturnPct,omitempty" jsonschema:"Expected annual return percentage (-100 to 100). Omit and set clear=true to remove."`
	Clear             bool     `json:"clear,omitempty" jsonschema:"Set true to clear this holding's custom expected return."`
}

type SetExpectedReturnsInput struct {
	Items []ExpectedReturnInput `json:"items" jsonschema:"Holdings and their expected annual returns (applied atomically, all or none)."`
}

// --- Debts ---

type DebtsListOutput struct {
	Items           []dto.DebtResponse `json:"items"`
	Count           int                `json:"count"`
	TotalBalanceUsd float64            `json:"totalBalanceUsd"`
}

type CreateDebtInput struct {
	Name              string   `json:"name" jsonschema:"Name of the debt (e.g. Visa Signature, Home Mortgage)."`
	Kind              string   `json:"kind,omitempty" jsonschema:"Debt category: CREDIT_CARD, LOAN, MORTGAGE, PERSONAL, or OTHER (default OTHER)."`
	Lender            string   `json:"lender,omitempty" jsonschema:"Optional bank, institution, or person owed."`
	BalanceUsd        float64  `json:"balanceUsd" jsonschema:"Remaining balance owed in USD (>= 0)."`
	InterestRatePct   *float64 `json:"interestRatePct,omitempty" jsonschema:"Optional annual interest rate percentage (0 to 200)."`
	MonthlyPaymentUsd *float64 `json:"monthlyPaymentUsd,omitempty" jsonschema:"Optional scheduled monthly payment in USD (>= 0)."`
	DueDay            *int     `json:"dueDay,omitempty" jsonschema:"Optional monthly payment due day (1 to 31)."`
	Notes             string   `json:"notes,omitempty" jsonschema:"Optional notes (up to 500 characters)."`
}

type UpdateDebtInput struct {
	Id                  string   `json:"id" jsonschema:"Debt UUID to update."`
	Name                *string  `json:"name,omitempty" jsonschema:"New debt name."`
	Kind                *string  `json:"kind,omitempty" jsonschema:"New kind: CREDIT_CARD, LOAN, MORTGAGE, PERSONAL, or OTHER."`
	Lender              *string  `json:"lender,omitempty" jsonschema:"New lender (pass empty string to clear)."`
	BalanceUsd          *float64 `json:"balanceUsd,omitempty" jsonschema:"New balance owed in USD (>= 0). Changing balance records a ledger movement."`
	BalanceChangeReason string   `json:"balanceChangeReason,omitempty" jsonschema:"Why balanceUsd changed: CORRECTION (default), PAYMENT (requires lower balance), CHARGE (requires higher balance), or INTEREST (requires higher balance)."`
	OccurredAt          string   `json:"occurredAt,omitempty" jsonschema:"When the balance change happened: YYYY-MM-DD or RFC 3339 timestamp."`
	Note                string   `json:"note,omitempty" jsonschema:"Optional note for the recorded balance-change movement."`
	InterestRatePct     *float64 `json:"interestRatePct,omitempty" jsonschema:"New annual interest rate percentage (0 to 200)."`
	ClearInterestRate   bool     `json:"clearInterestRate,omitempty" jsonschema:"Set true to clear interestRatePct."`
	MonthlyPaymentUsd   *float64 `json:"monthlyPaymentUsd,omitempty" jsonschema:"New monthly payment in USD (>= 0)."`
	ClearMonthlyPayment bool     `json:"clearMonthlyPayment,omitempty" jsonschema:"Set true to clear monthlyPaymentUsd."`
	DueDay              *int     `json:"dueDay,omitempty" jsonschema:"New payment due day (1 to 31)."`
	ClearDueDay         bool     `json:"clearDueDay,omitempty" jsonschema:"Set true to clear dueDay."`
	Notes               *string  `json:"notes,omitempty" jsonschema:"New notes (pass empty string to clear)."`
}

// --- Movements ---

type ListMovementsInput struct {
	HoldingId string   `json:"holdingId,omitempty" jsonschema:"Filter movements touching this holding UUID."`
	DebtId    string   `json:"debtId,omitempty" jsonschema:"Filter movements touching this debt UUID."`
	Kinds     []string `json:"kinds,omitempty" jsonschema:"Filter by movement kinds: OPENING, CLOSING, GAIN, LOSS, DEPOSIT, WITHDRAWAL, TRANSFER, ADJUSTMENT, DEBT_PAYMENT, DEBT_CHARGE, DEBT_INTEREST."`
	From      string   `json:"from,omitempty" jsonschema:"Start date (YYYY-MM-DD, start of UTC day) or RFC 3339 instant."`
	To        string   `json:"to,omitempty" jsonschema:"End date (YYYY-MM-DD, end of UTC day) or RFC 3339 instant."`
	Limit     int      `json:"limit,omitempty" jsonschema:"Page size between 1 and 200 (default 50)."`
	Cursor    string   `json:"cursor,omitempty" jsonschema:"Pagination cursor from a previous list_movements response."`
}

type SummarizeMovementsInput struct {
	From string `json:"from,omitempty" jsonschema:"Optional start date (YYYY-MM-DD) or RFC 3339 instant."`
	To   string `json:"to,omitempty" jsonschema:"Optional end date (YYYY-MM-DD) or RFC 3339 instant."`
}

type NewHoldingDestInput struct {
	Name       string `json:"name" jsonschema:"Name of the new destination holding created by the transfer."`
	AssetClass string `json:"assetClass" jsonschema:"Asset class of the new destination holding."`
	Platform   string `json:"platform" jsonschema:"Platform of the new destination holding."`
}

type RecordMovementInput struct {
	Kind          string               `json:"kind" jsonschema:"Movement kind: GAIN, LOSS, DEPOSIT, WITHDRAWAL, TRANSFER, DEBT_PAYMENT, DEBT_CHARGE, or DEBT_INTEREST."`
	AmountUsd     float64              `json:"amountUsd" jsonschema:"Positive USD amount (> 0)."`
	HoldingId     string               `json:"holdingId,omitempty" jsonschema:"Target holding UUID for GAIN, LOSS, DEPOSIT, or WITHDRAWAL."`
	FromHoldingId string               `json:"fromHoldingId,omitempty" jsonschema:"Source holding UUID for TRANSFER, or optional paying holding UUID for DEBT_PAYMENT."`
	ToHoldingId   string               `json:"toHoldingId,omitempty" jsonschema:"Destination holding UUID for TRANSFER, or optional receiving holding UUID for DEBT_CHARGE."`
	ToNewHolding  *NewHoldingDestInput `json:"toNewHolding,omitempty" jsonschema:"For TRANSFER only: create a brand-new destination holding instead of supplying toHoldingId."`
	FeeUsd        float64              `json:"feeUsd,omitempty" jsonschema:"Optional transfer fee in USD (TRANSFER only; destination receives amountUsd - feeUsd)."`
	DebtId        string               `json:"debtId,omitempty" jsonschema:"Target debt UUID for DEBT_PAYMENT, DEBT_CHARGE, or DEBT_INTEREST."`
	OccurredAt    string               `json:"occurredAt,omitempty" jsonschema:"Optional date (YYYY-MM-DD) or RFC 3339 timestamp (defaults to now)."`
	Note          string               `json:"note,omitempty" jsonschema:"Optional description (up to 200 characters)."`
}

// --- Projections & Snapshots ---

type ProjectWealthInput struct {
	MonthlyContributionUsd float64   `json:"monthlyContributionUsd" jsonschema:"Monthly savings contribution in USD (>= 0)."`
	Years                  int       `json:"years" jsonschema:"Projection horizon in years (1 to 50)."`
	AnnualYieldPct         *float64  `json:"annualYieldPct,omitempty" jsonschema:"Optional custom annual yield percentage (-100 to 100). Omit to use the portfolio's weighted expected return."`
	MilestonesUsd          []float64 `json:"milestonesUsd,omitempty" jsonschema:"Optional target net worth milestones in USD (up to 10 amounts; defaults to 150000 and 250000)."`
	InflationPct           float64   `json:"inflationPct,omitempty" jsonschema:"Optional annual inflation percentage (0 to 50) to compute real purchasing-power values."`
	ContributionGrowthPct  float64   `json:"contributionGrowthPct,omitempty" jsonschema:"Optional annual percentage increase applied to monthlyContributionUsd every 12 months (0 to 50)."`
}

type SnapshotsListOutput struct {
	Items []dto.SnapshotResponse `json:"items"`
	Count int                    `json:"count"`
}

type CreateSnapshotInput struct {
	CapturedAt    string   `json:"capturedAt,omitempty" jsonschema:"Leave empty to capture today's live net worth (AUTO). Set YYYY-MM-DD or RFC 3339 together with totalValueUsd to record a historical checkpoint (MANUAL)."`
	TotalValueUsd *float64 `json:"totalValueUsd,omitempty" jsonschema:"Historical net worth in USD (required when capturedAt is provided; may be negative if debts exceeded assets)."`
	AssetsUsd     *float64 `json:"assetsUsd,omitempty" jsonschema:"Optional historical total assets in USD (provide together with debtsUsd; assetsUsd - debtsUsd must equal totalValueUsd)."`
	DebtsUsd      *float64 `json:"debtsUsd,omitempty" jsonschema:"Optional historical total debts in USD (provide together with assetsUsd)."`
	Note          string   `json:"note,omitempty" jsonschema:"Optional note for a historical manual snapshot."`
}

// --- Asset Classes, Platforms & Preferences ---

type CreateAssetClassInput struct {
	Name              string   `json:"name" jsonschema:"New asset class name (up to 60 characters)."`
	Color             *string  `json:"color,omitempty" jsonschema:"Optional hex color like #2563eb."`
	Liquid            *bool    `json:"liquid,omitempty" jsonschema:"Optional flag indicating whether holdings in this class count as liquid."`
	ExpectedReturnPct *float64 `json:"expectedReturnPct,omitempty" jsonschema:"Optional default annual return percentage (-100 to 100) for holdings in this class without their own return."`
}

type UpdateAssetClassInput struct {
	CurrentName         string   `json:"currentName" jsonschema:"Current name of the asset class to update (e.g. Equity, Fixed Income)."`
	NewName             *string  `json:"newName,omitempty" jsonschema:"Optional new name to rename the class across all its holdings."`
	Color               *string  `json:"color,omitempty" jsonschema:"Optional hex color like #2563eb."`
	ClearColor          bool     `json:"clearColor,omitempty" jsonschema:"Set true to reset color to default."`
	Liquid              *bool    `json:"liquid,omitempty" jsonschema:"Optional liquidity override."`
	ResetLiquid         bool     `json:"resetLiquid,omitempty" jsonschema:"Set true to reset liquidity to the server default."`
	ExpectedReturnPct   *float64 `json:"expectedReturnPct,omitempty" jsonschema:"Optional default annual return percentage (-100 to 100)."`
	ClearExpectedReturn bool     `json:"clearExpectedReturn,omitempty" jsonschema:"Set true to clear the class default expected return."`
	MergeIfExists       bool     `json:"mergeIfExists,omitempty" jsonschema:"When renaming to an existing class name, set true to merge holdings into that class."`
}

type DeleteAssetClassInput struct {
	Name   string  `json:"name" jsonschema:"Name of the asset class to remove."`
	MoveTo *string `json:"moveTo,omitempty" jsonschema:"Target asset class name to move existing holdings into (required if the class currently has holdings)."`
}

type UpdatePlatformInput struct {
	CurrentName     string  `json:"currentName" jsonschema:"Current name of the platform to customize or rename (e.g. Binance)."`
	NewName         *string `json:"newName,omitempty" jsonschema:"Optional new name to rename the platform across all its holdings."`
	Type            *string `json:"type,omitempty" jsonschema:"Optional platform type label (e.g. Broker, Bank, Exchange, Wallet; up to 40 chars)."`
	ClearType       bool    `json:"clearType,omitempty" jsonschema:"Set true to reset platform type to default."`
	AvatarText      *string `json:"avatarText,omitempty" jsonschema:"Optional 1-2 character thumbnail text or single emoji."`
	ClearAvatarText bool    `json:"clearAvatarText,omitempty" jsonschema:"Set true to reset avatarText to default."`
	Color           *string `json:"color,omitempty" jsonschema:"Optional thumbnail background hex color like #1a2b3c."`
	ClearColor      bool    `json:"clearColor,omitempty" jsonschema:"Set true to reset background color to default."`
	TextColor       *string `json:"textColor,omitempty" jsonschema:"Optional thumbnail text hex color like #ffffff."`
	ClearTextColor  bool    `json:"clearTextColor,omitempty" jsonschema:"Set true to reset text color to default."`
	MergeIfExists   bool    `json:"mergeIfExists,omitempty" jsonschema:"When renaming to an existing platform name, set true to merge holdings into that platform."`
}

type UpdatePreferencesInput struct {
	ContributionUsd       *float64  `json:"contributionUsd,omitempty" jsonschema:"Saved monthly contribution in USD for Estimate view (0 to 1000000000)."`
	Years                 *int      `json:"years,omitempty" jsonschema:"Saved projection horizon in years (1 to 50)."`
	YieldMode             *string   `json:"yieldMode,omitempty" jsonschema:"Saved yield mode: PORTFOLIO or CUSTOM."`
	CustomYieldPct        *float64  `json:"customYieldPct,omitempty" jsonschema:"Saved custom annual yield percentage (-100 to 100)."`
	MilestonesUsd         []float64 `json:"milestonesUsd,omitempty" jsonschema:"Saved net worth milestones in USD (up to 10 amounts)."`
	InflationPct          *float64  `json:"inflationPct,omitempty" jsonschema:"Saved annual inflation percentage (0 to 50)."`
	ContributionGrowthPct *float64  `json:"contributionGrowthPct,omitempty" jsonschema:"Saved annual contribution growth percentage (0 to 50)."`
	AutoSnapshot          *string   `json:"autoSnapshot,omitempty" jsonschema:"Automatic snapshot cadence: OFF or MONTHLY."`
	DefaultView           *string   `json:"defaultView,omitempty" jsonschema:"Initial app view: dashboard, platforms, assets, debts, estimate, history, or settings."`
	HistoryPeriod         *string   `json:"historyPeriod,omitempty" jsonschema:"Default History period: 1M, 3M, 6M, YTD, 1Y, 3Y, or ALL."`
	Language              *string   `json:"language,omitempty" jsonschema:"Interface language: auto, en, or es."`
	ArsFxRate             *string   `json:"arsFxRate,omitempty" jsonschema:"Default Argentine dollar rate for ARS->USD conversion: AUTO (CCL for CEDEARs, MEP for others), MEP, CCL, BLUE, OFICIAL, or CRIPTO."`
}

func registerTools(server *sdkmcp.Server, deps Dependencies) {
	// 1. Portfolio overview
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "get_portfolio_overview",
		Title:       "Get Portfolio Overview",
		Description: "Returns the user's complete financial picture in one call: net worth summary, liquidity, expected return, all holdings, all debts with payoff schedules, available asset classes, and platforms.",
		Annotations: readOnlyTool("Get Portfolio Overview"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ EmptyInput) (*sdkmcp.CallToolResult, PortfolioOverviewOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, PortfolioOverviewOutput{}, err
		}
		out, err := loadPortfolioOverview(ctx, deps, userId)
		if err != nil {
			return nil, PortfolioOverviewOutput{}, toolError(ctx, err)
		}
		return nil, out, nil
	})

	// 2. List holdings
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "list_holdings",
		Title:       "List Holdings",
		Description: "Lists the user's asset holdings with their IDs, values in USD, platforms, asset classes, and expected returns. Optionally filters by platform or assetClass.",
		Annotations: readOnlyTool("List Holdings"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in ListHoldingsInput) (*sdkmcp.CallToolResult, HoldingsListOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, HoldingsListOutput{}, err
		}
		holdings, err := deps.Holdings.GetAllHoldings(ctx, userId)
		if err != nil {
			return nil, HoldingsListOutput{}, toolError(ctx, err)
		}
		platFilter := strings.TrimSpace(in.Platform)
		classFilter := strings.TrimSpace(in.AssetClass)
		items := make([]dto.HoldingResponse, 0, len(holdings))
		total := decimal.Zero
		for _, h := range holdings {
			if platFilter != "" && !strings.EqualFold(h.Platform.Value(), platFilter) {
				continue
			}
			if classFilter != "" && !strings.EqualFold(h.AssetClass.Value(), classFilter) {
				continue
			}
			items = append(items, toHoldingResponse(h))
			total = total.Add(h.Value.Amount())
		}
		return nil, HoldingsListOutput{
			Items:    items,
			Count:    len(items),
			TotalUsd: total.Round(2).InexactFloat64(),
		}, nil
	})

	// 3. Create holdings (single or batch, with dryRun)
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "create_holdings",
		Title:       "Create Holdings",
		Description: "Creates one or more asset holdings (1 to 100 at once), automatically creating any new platform and recording OPENING ledger movements. Supports both MANUAL (fixed valueUsd) and MARKET (live-priced from quantity + instrument) holdings. Set dryRun=true to validate and preview totals (including live prices) before saving.",
		Annotations: writeTool("Create Holdings", false),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in CreateHoldingsInput) (*sdkmcp.CallToolResult, CreateHoldingsOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, CreateHoldingsOutput{}, err
		}
		if len(in.Items) == 0 {
			return nil, CreateHoldingsOutput{}, toolError(ctx, appErrors.NewValidationErrors([]appErrors.ValidationError{
				{Field: "items", Message: "items must contain at least 1 holding"},
			}))
		}
		if len(in.Items) > maxBatchHoldings {
			return nil, CreateHoldingsOutput{}, toolError(ctx, appErrors.NewValidationErrors([]appErrors.ValidationError{
				{Field: "items", Message: fmt.Sprintf("items cannot exceed %d holdings per call", maxBatchHoldings)},
			}))
		}

		var valErrors []appErrors.ValidationError
		prepared := make([]preparedCreateItem, len(in.Items))
		for i, item := range in.Items {
			prefix := fmt.Sprintf("items[%d]", i)
			if _, err := model.NormalizeHoldingName(item.Name); err != nil {
				valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".name", Message: err.Error()})
			}
			if _, err := model.NewAssetClass(item.AssetClass); err != nil {
				valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".assetClass", Message: err.Error()})
			}
			if _, err := model.NewPlatformName(item.Platform); err != nil {
				valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".platform", Message: err.Error()})
			}
			var moneyVal model.Money
			if !inRange(item.ValueUsd, 0, maxHoldingValueUsd) {
				valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".valueUsd", Message: "valueUsd must be between 0 and 1000000000000000"})
			} else if money, err := model.NewMoneyFromFloat(item.ValueUsd); err != nil {
				valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".valueUsd", Message: err.Error()})
			} else {
				moneyVal = money
			}
			if item.ExpectedReturnPct != nil && !validReturn(*item.ExpectedReturnPct) {
				valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".expectedReturnPct", Message: model.ErrExpectedReturnOutOfRange.Error()})
			}

			rawMode := strings.TrimSpace(item.PricingMode)
			if rawMode == "" && item.Quantity != nil && item.Instrument != nil {
				rawMode = string(model.PricingModeMarket)
			}
			mode, modeErr := model.ParsePricingMode(rawMode)
			if modeErr != nil {
				valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".pricingMode", Message: modeErr.Error()})
			}

			var (
				qtyDec    decimal.Decimal
				instIn    *inbound.InstrumentInput
				instModel *model.Instrument
			)
			if mode == model.PricingModeMarket {
				if item.Quantity == nil {
					valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".quantity", Message: model.ErrQuantityRequired.Error()})
				} else if q, err := model.NewQuantityFromFloat(*item.Quantity); err != nil {
					valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".quantity", Message: err.Error()})
				} else {
					qtyDec = q
				}
				if item.Instrument == nil {
					valErrors = append(valErrors, appErrors.ValidationError{Field: prefix + ".instrument", Message: model.ErrInstrumentRequired.Error()})
				} else {
					inInst, mInst, iErrs := validateMCPInstrument(prefix, *item.Instrument)
					valErrors = append(valErrors, iErrs...)
					instIn = &inInst
					if len(iErrs) == 0 {
						instModel = &mInst
					}
				}
			}

			prepared[i] = preparedCreateItem{
				item:      item,
				mode:      mode,
				moneyVal:  moneyVal,
				qty:       qtyDec,
				instInput: instIn,
				instModel: instModel,
			}
		}
		if len(valErrors) > 0 {
			return nil, CreateHoldingsOutput{}, toolError(ctx, appErrors.NewValidationErrors(valErrors))
		}

		// Pre-check remaining holding quota so a multi-item batch fails cleanly upfront rather than midway.
		existing, err := deps.Holdings.GetAllHoldings(ctx, userId)
		if err != nil {
			return nil, CreateHoldingsOutput{}, toolError(ctx, err)
		}
		if len(existing)+len(in.Items) > model.MaxHoldingsPerUser {
			return nil, CreateHoldingsOutput{}, toolError(ctx, appErrors.NewLimitExceededError(fmt.Sprintf(
				"Creating %d holdings would exceed the %d-holding limit (currently %d).",
				len(in.Items), model.MaxHoldingsPerUser, len(existing),
			)))
		}

		if in.DryRun {
			addedTotal := previewDryRunTotal(ctx, deps, userId, prepared)
			return nil, CreateHoldingsOutput{
				DryRun:        true,
				Created:       []dto.HoldingResponse{},
				Count:         len(in.Items),
				AddedValueUsd: addedTotal.Round(2).InexactFloat64(),
			}, nil
		}

		created := make([]dto.HoldingResponse, 0, len(in.Items))
		actualTotal := decimal.Zero
		for _, p := range prepared {
			h, err := deps.Holdings.CreateHolding(ctx, inbound.CreateHoldingCommand{
				UserId:            userId,
				Name:              p.item.Name,
				AssetClass:        p.item.AssetClass,
				Platform:          p.item.Platform,
				ValueUsd:          p.item.ValueUsd,
				PricingMode:       string(p.mode),
				Quantity:          p.item.Quantity,
				Instrument:        p.instInput,
				ExpectedReturnPct: p.item.ExpectedReturnPct,
			})
			if err != nil {
				return nil, CreateHoldingsOutput{}, toolError(ctx, err)
			}
			created = append(created, toHoldingResponse(h))
			actualTotal = actualTotal.Add(h.Value.Amount())
		}

		return nil, CreateHoldingsOutput{
			DryRun:        false,
			Created:       created,
			Count:         len(created),
			AddedValueUsd: actualTotal.Round(2).InexactFloat64(),
		}, nil
	})

	// 4. Update holding
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "update_holding",
		Title:       "Update Holding",
		Description: "Updates an existing holding's name, assetClass, platform, valueUsd, pricingMode, quantity, instrument, or expectedReturnPct. Only fields supplied are modified. When valueUsd or quantity changes, valueChangeReason controls whether it is logged as MARKET (gain/loss), CASH_FLOW (deposit/withdrawal), or CORRECTION.",
		Annotations: writeTool("Update Holding", false),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in UpdateHoldingInput) (*sdkmcp.CallToolResult, dto.HoldingResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.HoldingResponse{}, err
		}
		holdingId, err := model.ParseHoldingId(strings.TrimSpace(in.Id))
		if err != nil {
			return nil, dto.HoldingResponse{}, toolError(ctx, appErrors.NewResourceNotFoundError("Holding "+in.Id+" not found"))
		}

		var problems []appErrors.ValidationError
		cmd := inbound.UpdateHoldingCommand{
			UserId:            userId,
			Id:                holdingId,
			Name:              in.Name,
			AssetClass:        in.AssetClass,
			Platform:          in.Platform,
			ValueChangeReason: in.ValueChangeReason,
			Note:              in.Note,
		}
		if in.ValueUsd != nil {
			if !inRange(*in.ValueUsd, 0, maxHoldingValueUsd) {
				problems = append(problems, appErrors.ValidationError{Field: "valueUsd", Message: "valueUsd must be between 0 and 1000000000000000"})
			} else {
				cmd.ValueUsd = in.ValueUsd
			}
		}
		if in.PricingMode != nil {
			if strings.TrimSpace(*in.PricingMode) == "" {
				problems = append(problems, appErrors.ValidationError{Field: "pricingMode", Message: model.ErrUnknownPricingMode.Error()})
			} else if _, err := model.ParsePricingMode(*in.PricingMode); err != nil {
				problems = append(problems, appErrors.ValidationError{Field: "pricingMode", Message: err.Error()})
			} else {
				cmd.PricingMode = in.PricingMode
			}
		}
		if in.Quantity != nil {
			if _, err := model.NewQuantityFromFloat(*in.Quantity); err != nil {
				problems = append(problems, appErrors.ValidationError{Field: "quantity", Message: err.Error()})
			} else {
				v := *in.Quantity
				cmd.Quantity = inbound.Change[float64]{Set: true, Value: &v}
			}
		}
		if in.Instrument != nil {
			instIn, _, iErrs := validateMCPInstrument("", *in.Instrument)
			problems = append(problems, iErrs...)
			cmd.Instrument = inbound.Change[inbound.InstrumentInput]{Set: true, Value: &instIn}
		}
		if strings.TrimSpace(in.OccurredAt) != "" {
			at, ok := parseWhen(strings.TrimSpace(in.OccurredAt), noon)
			if !ok {
				problems = append(problems, appErrors.ValidationError{Field: "occurredAt", Message: "occurredAt must be YYYY-MM-DD or RFC 3339"})
			} else {
				cmd.OccurredAt = &at
			}
		}
		switch {
		case in.ClearExpectedReturn && in.ExpectedReturnPct != nil:
			problems = append(problems, appErrors.ValidationError{Field: "expectedReturnPct", Message: "cannot set both expectedReturnPct and clearExpectedReturn"})
		case in.ClearExpectedReturn:
			cmd.ExpectedReturnPct = inbound.Change[float64]{Set: true}
		case in.ExpectedReturnPct != nil:
			if !validReturn(*in.ExpectedReturnPct) {
				problems = append(problems, appErrors.ValidationError{Field: "expectedReturnPct", Message: model.ErrExpectedReturnOutOfRange.Error()})
			} else {
				v := *in.ExpectedReturnPct
				cmd.ExpectedReturnPct = inbound.Change[float64]{Set: true, Value: &v}
			}
		}
		if len(problems) > 0 {
			return nil, dto.HoldingResponse{}, toolError(ctx, appErrors.NewValidationErrors(problems))
		}

		updated, err := deps.Holdings.UpdateHolding(ctx, cmd)
		if err != nil {
			return nil, dto.HoldingResponse{}, toolError(ctx, err)
		}
		return nil, toHoldingResponse(updated), nil
	})

	// 5. Set expected returns
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "set_expected_returns",
		Title:       "Set Expected Returns",
		Description: "Sets or clears expected annual return percentages for multiple holdings atomically (all or none).",
		Annotations: writeTool("Set Expected Returns", true),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in SetExpectedReturnsInput) (*sdkmcp.CallToolResult, HoldingsListOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, HoldingsListOutput{}, err
		}
		if len(in.Items) > model.MaxHoldingsPerUser {
			return nil, HoldingsListOutput{}, toolError(ctx, appErrors.NewValidationErrors([]appErrors.ValidationError{
				{Field: "items", Message: fmt.Sprintf("items cannot have more than %d entries", model.MaxHoldingsPerUser)},
			}))
		}

		var problems []appErrors.ValidationError
		seen := make(map[string]bool, len(in.Items))
		items := make([]inbound.ExpectedReturnItem, 0, len(in.Items))
		var unknown string
		for i, item := range in.Items {
			field := fmt.Sprintf("items[%d]", i)
			rawID := strings.TrimSpace(item.HoldingId)
			if rawID == "" {
				problems = append(problems, appErrors.ValidationError{Field: field + ".holdingId", Message: "holdingId is required"})
			} else if seen[rawID] {
				problems = append(problems, appErrors.ValidationError{Field: field + ".holdingId", Message: "holdingId appears more than once"})
			}
			seen[rawID] = true

			switch {
			case item.Clear && item.ExpectedReturnPct != nil:
				problems = append(problems, appErrors.ValidationError{Field: field + ".expectedReturnPct", Message: "cannot set both expectedReturnPct and clear"})
			case !item.Clear && item.ExpectedReturnPct == nil:
				problems = append(problems, appErrors.ValidationError{Field: field + ".expectedReturnPct", Message: "provide expectedReturnPct or set clear=true"})
			case item.ExpectedReturnPct != nil && !validReturn(*item.ExpectedReturnPct):
				problems = append(problems, appErrors.ValidationError{Field: field + ".expectedReturnPct", Message: model.ErrExpectedReturnOutOfRange.Error()})
			}

			id, parseErr := model.ParseHoldingId(rawID)
			if parseErr != nil {
				if unknown == "" && rawID != "" {
					unknown = rawID
				}
				continue
			}
			next := inbound.ExpectedReturnItem{HoldingId: id}
			if !item.Clear && item.ExpectedReturnPct != nil {
				v := *item.ExpectedReturnPct
				next.ExpectedReturnPct = &v
			}
			items = append(items, next)
		}
		if len(problems) > 0 {
			return nil, HoldingsListOutput{}, toolError(ctx, appErrors.NewValidationErrors(problems))
		}
		if unknown != "" {
			return nil, HoldingsListOutput{}, toolError(ctx, appErrors.NewResourceNotFoundError("Holding "+unknown+" not found"))
		}

		updated, err := deps.Holdings.SetExpectedReturns(ctx, userId, items)
		if err != nil {
			return nil, HoldingsListOutput{}, toolError(ctx, err)
		}
		out := make([]dto.HoldingResponse, len(updated))
		total := decimal.Zero
		for i, h := range updated {
			out[i] = toHoldingResponse(h)
			total = total.Add(h.Value.Amount())
		}
		return nil, HoldingsListOutput{
			Items:    out,
			Count:    len(out),
			TotalUsd: total.Round(2).InexactFloat64(),
		}, nil
	})

	// 6. Delete holding
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "delete_holding",
		Title:       "Delete Holding",
		Description: "Deletes a holding by ID and records its CLOSING movement in the activity log.",
		Annotations: destructiveTool("Delete Holding"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in ByIDInput) (*sdkmcp.CallToolResult, DeletedOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, DeletedOutput{}, err
		}
		id, err := model.ParseHoldingId(strings.TrimSpace(in.Id))
		if err != nil {
			return nil, DeletedOutput{}, toolError(ctx, appErrors.NewResourceNotFoundError("Holding "+in.Id+" not found"))
		}
		if err := deps.Holdings.DeleteHolding(ctx, userId, id); err != nil {
			return nil, DeletedOutput{}, toolError(ctx, err)
		}
		return nil, DeletedOutput{DeletedId: id.String()}, nil
	})

	// 7. List debts
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "list_debts",
		Title:       "List Debts",
		Description: "Lists all debts owed by the user, including balances, interest rates, monthly payments, and projected payoff schedules.",
		Annotations: readOnlyTool("List Debts"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ EmptyInput) (*sdkmcp.CallToolResult, DebtsListOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, DebtsListOutput{}, err
		}
		debts, err := deps.Debts.GetDebts(ctx, userId)
		if err != nil {
			return nil, DebtsListOutput{}, toolError(ctx, err)
		}
		items := make([]dto.DebtResponse, len(debts))
		total := decimal.Zero
		for i, d := range debts {
			items[i] = toDebtResponse(d)
			total = total.Add(d.Debt.Balance.Amount())
		}
		return nil, DebtsListOutput{
			Items:           items,
			Count:           len(items),
			TotalBalanceUsd: total.Round(2).InexactFloat64(),
		}, nil
	})

	// 8. Create debt
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "create_debt",
		Title:       "Create Debt",
		Description: "Adds a new debt (credit card, loan, mortgage, personal debt, or other) and records its OPENING ledger movement.",
		Annotations: writeTool("Create Debt", false),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in CreateDebtInput) (*sdkmcp.CallToolResult, dto.DebtResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.DebtResponse{}, err
		}
		var problems []appErrors.ValidationError
		if !inRange(in.BalanceUsd, 0, maxHoldingValueUsd) {
			problems = append(problems, appErrors.ValidationError{Field: "balanceUsd", Message: "balanceUsd must be between 0 and 1000000000000000"})
		}
		if in.InterestRatePct != nil && !inRange(*in.InterestRatePct, 0, maxInterestRatePct) {
			problems = append(problems, appErrors.ValidationError{Field: "interestRatePct", Message: "interestRatePct must be between 0 and 200"})
		}
		if in.MonthlyPaymentUsd != nil && !inRange(*in.MonthlyPaymentUsd, 0, maxHoldingValueUsd) {
			problems = append(problems, appErrors.ValidationError{Field: "monthlyPaymentUsd", Message: "monthlyPaymentUsd must be between 0 and 1000000000000000"})
		}
		if len(problems) > 0 {
			return nil, dto.DebtResponse{}, toolError(ctx, appErrors.NewValidationErrors(problems))
		}

		created, err := deps.Debts.CreateDebt(ctx, inbound.CreateDebtCommand{
			UserId:            userId,
			Name:              in.Name,
			Lender:            in.Lender,
			Kind:              in.Kind,
			BalanceUsd:        in.BalanceUsd,
			InterestRatePct:   in.InterestRatePct,
			MonthlyPaymentUsd: in.MonthlyPaymentUsd,
			DueDay:            in.DueDay,
			Notes:             in.Notes,
		})
		if err != nil {
			return nil, dto.DebtResponse{}, toolError(ctx, err)
		}
		return nil, toDebtResponse(created), nil
	})

	// 9. Update debt
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "update_debt",
		Title:       "Update Debt",
		Description: "Updates an existing debt's terms or remaining balanceUsd. Only fields supplied are changed. Changing balanceUsd records a ledger movement with balanceChangeReason (CORRECTION, PAYMENT, CHARGE, or INTEREST).",
		Annotations: writeTool("Update Debt", false),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in UpdateDebtInput) (*sdkmcp.CallToolResult, dto.DebtResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.DebtResponse{}, err
		}
		debtId, err := model.ParseDebtId(strings.TrimSpace(in.Id))
		if err != nil {
			return nil, dto.DebtResponse{}, toolError(ctx, appErrors.NewResourceNotFoundError("Debt "+in.Id+" not found"))
		}

		var problems []appErrors.ValidationError
		cmd := inbound.UpdateDebtCommand{
			UserId:              userId,
			Id:                  debtId,
			Name:                in.Name,
			Lender:              in.Lender,
			Kind:                in.Kind,
			Notes:               in.Notes,
			BalanceChangeReason: in.BalanceChangeReason,
			Note:                in.Note,
		}
		if in.BalanceUsd != nil {
			if !inRange(*in.BalanceUsd, 0, maxHoldingValueUsd) {
				problems = append(problems, appErrors.ValidationError{Field: "balanceUsd", Message: "balanceUsd must be between 0 and 1000000000000000"})
			} else {
				cmd.BalanceUsd = in.BalanceUsd
			}
		}
		if strings.TrimSpace(in.OccurredAt) != "" {
			at, ok := parseWhen(strings.TrimSpace(in.OccurredAt), noon)
			if !ok {
				problems = append(problems, appErrors.ValidationError{Field: "occurredAt", Message: "occurredAt must be YYYY-MM-DD or RFC 3339"})
			} else {
				cmd.OccurredAt = &at
			}
		}
		switch {
		case in.ClearInterestRate && in.InterestRatePct != nil:
			problems = append(problems, appErrors.ValidationError{Field: "interestRatePct", Message: "cannot set both interestRatePct and clearInterestRate"})
		case in.ClearInterestRate:
			cmd.InterestRatePct = inbound.Change[float64]{Set: true}
		case in.InterestRatePct != nil:
			if !inRange(*in.InterestRatePct, 0, maxInterestRatePct) {
				problems = append(problems, appErrors.ValidationError{Field: "interestRatePct", Message: "interestRatePct must be between 0 and 200"})
			} else {
				v := *in.InterestRatePct
				cmd.InterestRatePct = inbound.Change[float64]{Set: true, Value: &v}
			}
		}
		switch {
		case in.ClearMonthlyPayment && in.MonthlyPaymentUsd != nil:
			problems = append(problems, appErrors.ValidationError{Field: "monthlyPaymentUsd", Message: "cannot set both monthlyPaymentUsd and clearMonthlyPayment"})
		case in.ClearMonthlyPayment:
			cmd.MonthlyPaymentUsd = inbound.Change[float64]{Set: true}
		case in.MonthlyPaymentUsd != nil:
			if !inRange(*in.MonthlyPaymentUsd, 0, maxHoldingValueUsd) {
				problems = append(problems, appErrors.ValidationError{Field: "monthlyPaymentUsd", Message: "monthlyPaymentUsd must be between 0 and 1000000000000000"})
			} else {
				v := *in.MonthlyPaymentUsd
				cmd.MonthlyPaymentUsd = inbound.Change[float64]{Set: true, Value: &v}
			}
		}
		switch {
		case in.ClearDueDay && in.DueDay != nil:
			problems = append(problems, appErrors.ValidationError{Field: "dueDay", Message: "cannot set both dueDay and clearDueDay"})
		case in.ClearDueDay:
			cmd.DueDay = inbound.Change[int]{Set: true}
		case in.DueDay != nil:
			v := *in.DueDay
			cmd.DueDay = inbound.Change[int]{Set: true, Value: &v}
		}
		if len(problems) > 0 {
			return nil, dto.DebtResponse{}, toolError(ctx, appErrors.NewValidationErrors(problems))
		}

		updated, err := deps.Debts.UpdateDebt(ctx, cmd)
		if err != nil {
			return nil, dto.DebtResponse{}, toolError(ctx, err)
		}
		return nil, toDebtResponse(updated), nil
	})

	// 10. Delete debt
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "delete_debt",
		Title:       "Delete Debt",
		Description: "Removes a debt by ID and records its CLOSING movement in the activity log.",
		Annotations: destructiveTool("Delete Debt"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in ByIDInput) (*sdkmcp.CallToolResult, DeletedOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, DeletedOutput{}, err
		}
		id, err := model.ParseDebtId(strings.TrimSpace(in.Id))
		if err != nil {
			return nil, DeletedOutput{}, toolError(ctx, appErrors.NewResourceNotFoundError("Debt "+in.Id+" not found"))
		}
		if err := deps.Debts.DeleteDebt(ctx, userId, id); err != nil {
			return nil, DeletedOutput{}, toolError(ctx, err)
		}
		return nil, DeletedOutput{DeletedId: id.String()}, nil
	})

	// 11. List movements
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "list_movements",
		Title:       "List Movements",
		Description: "Lists the ledger activity log newest first, optionally filtered by holdingId, debtId, kinds, and date period, with cursor pagination.",
		Annotations: readOnlyTool("List Movements"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in ListMovementsInput) (*sdkmcp.CallToolResult, dto.MovementListResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.MovementListResponse{}, err
		}
		query := inbound.MovementQuery{Limit: defaultMovementsLimit}
		var problems []appErrors.ValidationError

		if raw := strings.TrimSpace(in.HoldingId); raw != "" {
			if id, err := model.ParseHoldingId(raw); err != nil {
				problems = append(problems, appErrors.ValidationError{Field: "holdingId", Message: "holdingId must be a valid UUID"})
			} else {
				query.Filter.HoldingId = &id
			}
		}
		if raw := strings.TrimSpace(in.DebtId); raw != "" {
			if id, err := model.ParseDebtId(raw); err != nil {
				problems = append(problems, appErrors.ValidationError{Field: "debtId", Message: "debtId must be a valid UUID"})
			} else {
				query.Filter.DebtId = &id
			}
		}
		for _, part := range in.Kinds {
			k, err := model.ParseMovementKind(strings.TrimSpace(part))
			if err != nil {
				problems = append(problems, appErrors.ValidationError{
					Field:   "kinds",
					Message: "each kind must be one of OPENING, CLOSING, GAIN, LOSS, DEPOSIT, WITHDRAWAL, TRANSFER, ADJUSTMENT, DEBT_PAYMENT, DEBT_CHARGE, DEBT_INTEREST",
				})
				break
			}
			query.Filter.Kinds = append(query.Filter.Kinds, k)
		}
		from, to, boundErrs := parseBounds(in.From, in.To)
		problems = append(problems, boundErrs...)
		query.Filter.From, query.Filter.To = from, to

		if in.Limit != 0 {
			if in.Limit < 1 || in.Limit > maxMovementsLimit {
				problems = append(problems, appErrors.ValidationError{Field: "limit", Message: "limit must be between 1 and 200"})
			} else {
				query.Limit = in.Limit
			}
		}
		if raw := strings.TrimSpace(in.Cursor); raw != "" {
			c, ok := decodeCursor(raw)
			if !ok {
				problems = append(problems, appErrors.ValidationError{Field: "cursor", Message: "invalid pagination cursor"})
			} else {
				query.After = &c
			}
		}
		if len(problems) > 0 {
			return nil, dto.MovementListResponse{}, toolError(ctx, appErrors.NewValidationErrors(problems))
		}

		list, err := deps.Movements.ListMovements(ctx, userId, query)
		if err != nil {
			return nil, dto.MovementListResponse{}, toolError(ctx, err)
		}
		res := dto.MovementListResponse{Items: make([]dto.MovementResponse, len(list.Items))}
		for i, view := range list.Items {
			res.Items[i] = toMovementResponse(view)
		}
		if list.Next != nil {
			cursor := encodeCursor(*list.Next)
			res.NextCursor = &cursor
		}
		return nil, res, nil
	})

	// 12. Summarize movements
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "summarize_movements",
		Title:       "Summarize Period Movements",
		Description: "Aggregates ledger movements over a date range by category and attributes the net worth change to investment performance, saving, added/removed positions, and corrections.",
		Annotations: readOnlyTool("Summarize Period Movements"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in SummarizeMovementsInput) (*sdkmcp.CallToolResult, dto.MovementsSummaryResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.MovementsSummaryResponse{}, err
		}
		from, to, problems := parseBounds(in.From, in.To)
		if len(problems) > 0 {
			return nil, dto.MovementsSummaryResponse{}, toolError(ctx, appErrors.NewValidationErrors(problems))
		}
		result, err := deps.Movements.SummarizeMovements(ctx, userId, from, to)
		if err != nil {
			return nil, dto.MovementsSummaryResponse{}, toolError(ctx, err)
		}
		s := result.Summary
		totals := make(map[string]float64, len(s.Totals))
		for bucket, total := range s.Totals {
			totals[string(bucket)] = total.Round(2).InexactFloat64()
		}
		return nil, dto.MovementsSummaryResponse{
			From:      result.From,
			To:        result.To,
			Count:     s.Count,
			Transfers: s.Transfers,
			TotalsUsd: totals,
			NetWorthEffectUsd: dto.NetWorthEffectDTO{
				Investments:  s.Effect.Investments.Round(2).InexactFloat64(),
				Saving:       s.Effect.Saving.Round(2).InexactFloat64(),
				AddedRemoved: s.Effect.AddedRemoved.Round(2).InexactFloat64(),
				Corrections:  s.Effect.Corrections.Round(2).InexactFloat64(),
			},
		}, nil
	})

	// 13. Record movement
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "record_movement",
		Title:       "Record Movement",
		Description: "Records a financial movement and atomically updates affected holding/debt balances: GAIN, LOSS, DEPOSIT, or WITHDRAWAL on holdingId; TRANSFER from fromHoldingId to toHoldingId (or toNewHolding); DEBT_PAYMENT (optionally funded from fromHoldingId), DEBT_CHARGE (optionally deposited into toHoldingId), or DEBT_INTEREST on debtId.",
		Annotations: writeTool("Record Movement", false),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in RecordMovementInput) (*sdkmcp.CallToolResult, dto.MovementResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.MovementResponse{}, err
		}
		if in.AmountUsd > maxHoldingValueUsd || in.FeeUsd > maxHoldingValueUsd {
			return nil, dto.MovementResponse{}, toolError(ctx, appErrors.NewValidationErrors([]appErrors.ValidationError{
				{Field: "amountUsd", Message: "Amount is too large"},
			}))
		}
		cmd := inbound.RecordMovementCommand{
			UserId:    userId,
			Kind:      strings.TrimSpace(in.Kind),
			AmountUsd: in.AmountUsd,
			FeeUsd:    in.FeeUsd,
			Note:      in.Note,
		}
		if raw := strings.TrimSpace(in.OccurredAt); raw != "" {
			at, ok := parseWhen(raw, noon)
			if !ok {
				return nil, dto.MovementResponse{}, toolError(ctx, appErrors.NewValidationErrors([]appErrors.ValidationError{
					{Field: "occurredAt", Message: "occurredAt must be YYYY-MM-DD or RFC 3339"},
				}))
			}
			cmd.OccurredAt = &at
		}
		for _, ref := range []struct {
			raw string
			dst **model.HoldingId
		}{
			{strings.TrimSpace(in.HoldingId), &cmd.HoldingId},
			{strings.TrimSpace(in.FromHoldingId), &cmd.FromHoldingId},
			{strings.TrimSpace(in.ToHoldingId), &cmd.ToHoldingId},
		} {
			if ref.raw != "" {
				id, err := model.ParseHoldingId(ref.raw)
				if err != nil {
					return nil, dto.MovementResponse{}, toolError(ctx, appErrors.NewResourceNotFoundError("Holding "+ref.raw+" not found"))
				}
				*ref.dst = &id
			}
		}
		if raw := strings.TrimSpace(in.DebtId); raw != "" {
			id, err := model.ParseDebtId(raw)
			if err != nil {
				return nil, dto.MovementResponse{}, toolError(ctx, appErrors.NewResourceNotFoundError("Debt "+raw+" not found"))
			}
			cmd.DebtId = &id
		}
		if in.ToNewHolding != nil {
			cmd.ToNewHolding = &inbound.NewHoldingInput{
				Name:       in.ToNewHolding.Name,
				AssetClass: in.ToNewHolding.AssetClass,
				Platform:   in.ToNewHolding.Platform,
			}
		}

		view, err := deps.Movements.RecordMovement(ctx, cmd)
		if err != nil {
			return nil, dto.MovementResponse{}, toolError(ctx, err)
		}
		return nil, toMovementResponse(view), nil
	})

	// 14. Undo movement
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "undo_movement",
		Title:       "Undo Movement",
		Description: "Reverts a previously recorded movement by applying inverse deltas to the holdings/debts it touched and removing the movement entry.",
		Annotations: destructiveTool("Undo Movement"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in ByIDInput) (*sdkmcp.CallToolResult, DeletedOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, DeletedOutput{}, err
		}
		id, err := model.ParseMovementId(strings.TrimSpace(in.Id))
		if err != nil {
			return nil, DeletedOutput{}, toolError(ctx, appErrors.NewResourceNotFoundError("Movement "+in.Id+" not found"))
		}
		if err := deps.Movements.RevertMovement(ctx, userId, id); err != nil {
			return nil, DeletedOutput{}, toolError(ctx, err)
		}
		return nil, DeletedOutput{DeletedId: id.String()}, nil
	})

	// 15. Project wealth
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "project_wealth",
		Title:       "Project Future Wealth",
		Description: "Simulates month-by-month compound portfolio growth, debt amortization, inflation-adjusted real net worth, and time-to-milestone estimates over 1 to 50 years.",
		Annotations: readOnlyTool("Project Future Wealth"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in ProjectWealthInput) (*sdkmcp.CallToolResult, dto.ProjectionResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.ProjectionResponse{}, err
		}
		var problems []appErrors.ValidationError
		if !inRange(in.MonthlyContributionUsd, 0, maxMonthlyContributionUsd) {
			problems = append(problems, appErrors.ValidationError{Field: "monthlyContributionUsd", Message: "monthlyContributionUsd must be between 0 and 1000000000"})
		}
		if in.Years < 1 || in.Years > model.MaxProjectionYears {
			problems = append(problems, appErrors.ValidationError{Field: "years", Message: "years must be between 1 and 50"})
		}
		if in.AnnualYieldPct != nil && !inRange(*in.AnnualYieldPct, -100, 100) {
			problems = append(problems, appErrors.ValidationError{Field: "annualYieldPct", Message: model.ErrYieldOutOfRange.Error()})
		}
		if !inRange(in.InflationPct, 0, 50) {
			problems = append(problems, appErrors.ValidationError{Field: "inflationPct", Message: model.ErrInflationOutOfRange.Error()})
		}
		if !inRange(in.ContributionGrowthPct, 0, 50) {
			problems = append(problems, appErrors.ValidationError{Field: "contributionGrowthPct", Message: model.ErrContributionGrowthOutOfRange.Error()})
		}
		milestones := defaultEstimateMilestones
		if len(in.MilestonesUsd) > 0 {
			if len(in.MilestonesUsd) > model.MaxProjectionMilestones {
				problems = append(problems, appErrors.ValidationError{Field: "milestonesUsd", Message: model.ErrTooManyMilestones.Error()})
			} else {
				for _, m := range in.MilestonesUsd {
					if _, err := model.NewMilestone(m); err != nil {
						problems = append(problems, appErrors.ValidationError{Field: "milestonesUsd", Message: model.ErrMilestoneOutOfRange.Error()})
						break
					}
				}
				milestones = in.MilestonesUsd
			}
		}
		if len(problems) > 0 {
			return nil, dto.ProjectionResponse{}, toolError(ctx, appErrors.NewValidationErrors(problems))
		}

		res, err := deps.Projections.Project(ctx, inbound.ProjectionRequest{
			UserId:                userId,
			MonthlyContribution:   in.MonthlyContributionUsd,
			AnnualYieldPct:        in.AnnualYieldPct,
			Years:                 in.Years,
			Milestones:            milestones,
			InflationPct:          in.InflationPct,
			ContributionGrowthPct: in.ContributionGrowthPct,
		})
		if err != nil {
			return nil, dto.ProjectionResponse{}, toolError(ctx, err)
		}
		return nil, toProjectionResponse(res), nil
	})

	// 16. List snapshots
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "list_snapshots",
		Title:       "List Net Worth Snapshots",
		Description: "Lists all saved net worth history checkpoints (automatic and manual) with percentage changes between consecutive points.",
		Annotations: readOnlyTool("List Net Worth Snapshots"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ EmptyInput) (*sdkmcp.CallToolResult, SnapshotsListOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, SnapshotsListOutput{}, err
		}
		snapshots, err := deps.Snapshots.GetSnapshots(ctx, userId)
		if err != nil {
			return nil, SnapshotsListOutput{}, toolError(ctx, err)
		}
		items := make([]dto.SnapshotResponse, len(snapshots))
		for i, s := range snapshots {
			items[i] = toSnapshotResponse(s.Snapshot)
			if s.ChangePctFromPrevious != nil {
				val, _ := s.ChangePctFromPrevious.Round(1).Float64()
				items[i].ChangePctFromPrevious = &val
			}
		}
		return nil, SnapshotsListOutput{Items: items, Count: len(items)}, nil
	})

	// 17. Create snapshot
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "create_snapshot",
		Title:       "Create Net Worth Snapshot",
		Description: "Saves a net worth checkpoint. Call with no arguments to snapshot current live net worth (AUTO), or provide capturedAt and totalValueUsd to backfill a historical checkpoint (MANUAL).",
		Annotations: writeTool("Create Net Worth Snapshot", false),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in CreateSnapshotInput) (*sdkmcp.CallToolResult, dto.SnapshotResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.SnapshotResponse{}, err
		}
		isCurrent := strings.TrimSpace(in.CapturedAt) == "" && in.TotalValueUsd == nil && in.AssetsUsd == nil && in.DebtsUsd == nil && strings.TrimSpace(in.Note) == ""
		if isCurrent {
			snap, err := deps.Snapshots.CreateSnapshot(ctx, userId)
			if err != nil {
				return nil, dto.SnapshotResponse{}, toolError(ctx, err)
			}
			return nil, toSnapshotResponse(snap), nil
		}

		var problems []appErrors.ValidationError
		cmd := inbound.ManualSnapshotCommand{
			UserId:    userId,
			AssetsUsd: in.AssetsUsd,
			DebtsUsd:  in.DebtsUsd,
			Note:      in.Note,
		}
		if strings.TrimSpace(in.CapturedAt) == "" {
			problems = append(problems, appErrors.ValidationError{Field: "capturedAt", Message: "capturedAt is required for a manual snapshot"})
		} else if at, ok := parseWhen(strings.TrimSpace(in.CapturedAt), noon); !ok {
			problems = append(problems, appErrors.ValidationError{Field: "capturedAt", Message: "capturedAt must be YYYY-MM-DD or RFC 3339"})
		} else {
			cmd.CapturedAt = at
		}
		if in.TotalValueUsd == nil {
			problems = append(problems, appErrors.ValidationError{Field: "totalValueUsd", Message: "totalValueUsd is required for a manual snapshot"})
		} else if !inRange(*in.TotalValueUsd, -maxHoldingValueUsd, maxHoldingValueUsd) {
			problems = append(problems, appErrors.ValidationError{Field: "totalValueUsd", Message: "totalValueUsd is out of range"})
		} else {
			cmd.TotalValueUsd = *in.TotalValueUsd
		}
		if in.AssetsUsd != nil && !inRange(*in.AssetsUsd, 0, maxHoldingValueUsd) {
			problems = append(problems, appErrors.ValidationError{Field: "assetsUsd", Message: "assetsUsd must be >= 0"})
		}
		if in.DebtsUsd != nil && !inRange(*in.DebtsUsd, 0, maxHoldingValueUsd) {
			problems = append(problems, appErrors.ValidationError{Field: "debtsUsd", Message: "debtsUsd must be >= 0"})
		}
		if len(problems) > 0 {
			return nil, dto.SnapshotResponse{}, toolError(ctx, appErrors.NewValidationErrors(problems))
		}

		snap, err := deps.Snapshots.CreateManualSnapshot(ctx, cmd)
		if err != nil {
			return nil, dto.SnapshotResponse{}, toolError(ctx, err)
		}
		return nil, toSnapshotResponse(snap), nil
	})

	// 18. Delete snapshot
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "delete_snapshot",
		Title:       "Delete Net Worth Snapshot",
		Description: "Deletes a net worth snapshot checkpoint by ID.",
		Annotations: destructiveTool("Delete Net Worth Snapshot"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in ByIDInput) (*sdkmcp.CallToolResult, DeletedOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, DeletedOutput{}, err
		}
		id, err := model.ParseSnapshotId(strings.TrimSpace(in.Id))
		if err != nil {
			return nil, DeletedOutput{}, toolError(ctx, appErrors.NewResourceNotFoundError("Snapshot "+in.Id+" not found"))
		}
		if err := deps.Snapshots.DeleteSnapshot(ctx, userId, id); err != nil {
			return nil, DeletedOutput{}, toolError(ctx, err)
		}
		return nil, DeletedOutput{DeletedId: id.String()}, nil
	})

	// 19. Create asset class
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "create_asset_class",
		Title:       "Create Asset Class",
		Description: "Creates a custom asset class (or unhides a removed default class) with optional color, liquidity flag, and default expected annual return.",
		Annotations: writeTool("Create Asset Class", false),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in CreateAssetClassInput) (*sdkmcp.CallToolResult, dto.AssetClassResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.AssetClassResponse{}, err
		}
		created, err := deps.AssetClasses.CreateAssetClass(ctx, inbound.CreateAssetClassCommand{
			UserId:            userId,
			Name:              in.Name,
			Color:             in.Color,
			Liquid:            in.Liquid,
			ExpectedReturnPct: in.ExpectedReturnPct,
		})
		if err != nil {
			return nil, dto.AssetClassResponse{}, toolError(ctx, err)
		}
		return nil, toAssetClassResponse(created), nil
	})

	// 20. Update asset class
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "update_asset_class",
		Title:       "Update Asset Class",
		Description: "Updates an asset class's name (renaming or merging across all holdings), color, liquidity flag, or default expected annual return.",
		Annotations: writeTool("Update Asset Class", false),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in UpdateAssetClassInput) (*sdkmcp.CallToolResult, dto.AssetClassResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.AssetClassResponse{}, err
		}
		ac, err := model.NewAssetClass(in.CurrentName)
		if err != nil {
			return nil, dto.AssetClassResponse{}, toolError(ctx, appErrors.NewResourceNotFoundError("Asset class "+in.CurrentName+" not found"))
		}
		cmd := inbound.UpdateAssetClassCommand{
			UserId:        userId,
			Id:            model.AssetClassId(ac),
			Name:          in.NewName,
			MergeIfExists: in.MergeIfExists,
		}
		if in.ClearColor {
			cmd.Color = inbound.Change[string]{Set: true}
		} else if in.Color != nil {
			v := *in.Color
			cmd.Color = inbound.Change[string]{Set: true, Value: &v}
		}
		if in.ResetLiquid {
			cmd.Liquid = inbound.Change[bool]{Set: true}
		} else if in.Liquid != nil {
			v := *in.Liquid
			cmd.Liquid = inbound.Change[bool]{Set: true, Value: &v}
		}
		if in.ClearExpectedReturn {
			cmd.ExpectedReturnPct = inbound.Change[float64]{Set: true}
		} else if in.ExpectedReturnPct != nil {
			v := *in.ExpectedReturnPct
			cmd.ExpectedReturnPct = inbound.Change[float64]{Set: true, Value: &v}
		}

		updated, err := deps.AssetClasses.UpdateAssetClass(ctx, cmd)
		if err != nil {
			return nil, dto.AssetClassResponse{}, toolError(ctx, err)
		}
		return nil, toAssetClassResponse(updated), nil
	})

	// 21. Delete asset class
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "delete_asset_class",
		Title:       "Delete Asset Class",
		Description: "Removes an asset class. If any holdings currently use it, provide moveTo to reassign them to another class.",
		Annotations: destructiveTool("Delete Asset Class"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in DeleteAssetClassInput) (*sdkmcp.CallToolResult, DeletedOutput, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, DeletedOutput{}, err
		}
		ac, err := model.NewAssetClass(in.Name)
		if err != nil {
			return nil, DeletedOutput{}, toolError(ctx, appErrors.NewResourceNotFoundError("Asset class "+in.Name+" not found"))
		}
		err = deps.AssetClasses.DeleteAssetClass(ctx, inbound.DeleteAssetClassCommand{
			UserId: userId,
			Id:     model.AssetClassId(ac),
			MoveTo: in.MoveTo,
		})
		if err != nil {
			return nil, DeletedOutput{}, toolError(ctx, err)
		}
		return nil, DeletedOutput{DeletedId: ac.Value()}, nil
	})

	// 22. Update platform
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "update_platform",
		Title:       "Update Platform",
		Description: "Customizes a platform's type, thumbnail avatarText, background color, textColor, or renames/merges it across all holdings.",
		Annotations: writeTool("Update Platform", false),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in UpdatePlatformInput) (*sdkmcp.CallToolResult, dto.PlatformResponse, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.PlatformResponse{}, err
		}
		pn, err := model.NewPlatformName(in.CurrentName)
		if err != nil {
			return nil, dto.PlatformResponse{}, toolError(ctx, appErrors.NewResourceNotFoundError("Platform "+in.CurrentName+" not found"))
		}
		cmd := inbound.UpdatePlatformCommand{
			UserId:        userId,
			Id:            model.PlatformId(model.PlatformKey(pn)),
			Name:          in.NewName,
			MergeIfExists: in.MergeIfExists,
		}
		if in.ClearType {
			cmd.Type = inbound.Change[string]{Set: true}
		} else if in.Type != nil {
			v := *in.Type
			cmd.Type = inbound.Change[string]{Set: true, Value: &v}
		}
		if in.ClearAvatarText {
			cmd.AvatarText = inbound.Change[string]{Set: true}
		} else if in.AvatarText != nil {
			v := *in.AvatarText
			cmd.AvatarText = inbound.Change[string]{Set: true, Value: &v}
		}
		if in.ClearColor {
			cmd.Color = inbound.Change[string]{Set: true}
		} else if in.Color != nil {
			v := *in.Color
			cmd.Color = inbound.Change[string]{Set: true, Value: &v}
		}
		if in.ClearTextColor {
			cmd.TextColor = inbound.Change[string]{Set: true}
		} else if in.TextColor != nil {
			v := *in.TextColor
			cmd.TextColor = inbound.Change[string]{Set: true, Value: &v}
		}

		updated, err := deps.Platforms.UpdatePlatform(ctx, cmd)
		if err != nil {
			return nil, dto.PlatformResponse{}, toolError(ctx, err)
		}
		return nil, toPlatformResponse(updated), nil
	})

	// 23. Get preferences
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "get_preferences",
		Title:       "Get User Preferences",
		Description: "Returns the user's saved Estimate defaults, automatic monthly snapshot setting, initial view, History period, language, and default Argentine FX rate (arsFxRate).",
		Annotations: readOnlyTool("Get User Preferences"),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ EmptyInput) (*sdkmcp.CallToolResult, dto.PreferencesDocument, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.PreferencesDocument{}, err
		}
		prefs, err := deps.Preferences.GetPreferences(ctx, userId)
		if err != nil {
			return nil, dto.PreferencesDocument{}, toolError(ctx, err)
		}
		return nil, toPreferencesDocument(prefs), nil
	})

	// 24. Update preferences (partial merge over existing preferences)
	sdkmcp.AddTool(server, &sdkmcp.Tool{
		Name:        "update_preferences",
		Title:       "Update User Preferences",
		Description: "Updates one or more user preferences (Estimate defaults, autoSnapshot, defaultView, historyPeriod, language, arsFxRate), keeping unspecified fields as currently saved.",
		Annotations: writeTool("Update User Preferences", true),
	}, func(ctx context.Context, _ *sdkmcp.CallToolRequest, in UpdatePreferencesInput) (*sdkmcp.CallToolResult, dto.PreferencesDocument, error) {
		userId, err := requireUser(ctx)
		if err != nil {
			return nil, dto.PreferencesDocument{}, err
		}
		current, err := deps.Preferences.GetPreferences(ctx, userId)
		if err != nil {
			return nil, dto.PreferencesDocument{}, toolError(ctx, err)
		}
		doc := toPreferencesDocument(current)
		if in.ContributionUsd != nil {
			doc.Estimate.ContributionUsd = *in.ContributionUsd
		}
		if in.Years != nil {
			doc.Estimate.Years = *in.Years
		}
		if in.YieldMode != nil {
			doc.Estimate.YieldMode = *in.YieldMode
		}
		if in.CustomYieldPct != nil {
			doc.Estimate.CustomYieldPct = *in.CustomYieldPct
		}
		if in.MilestonesUsd != nil {
			doc.Estimate.MilestonesUsd = in.MilestonesUsd
		}
		if in.InflationPct != nil {
			doc.Estimate.InflationPct = *in.InflationPct
		}
		if in.ContributionGrowthPct != nil {
			doc.Estimate.ContributionGrowthPct = *in.ContributionGrowthPct
		}
		if in.AutoSnapshot != nil {
			doc.AutoSnapshot = *in.AutoSnapshot
		}
		if in.DefaultView != nil {
			doc.DefaultView = *in.DefaultView
		}
		if in.HistoryPeriod != nil {
			doc.HistoryPeriod = *in.HistoryPeriod
		}
		if in.Language != nil {
			doc.Language = *in.Language
		}
		if in.ArsFxRate != nil {
			doc.ArsFxRate = *in.ArsFxRate
		}

		saved, err := deps.Preferences.ReplacePreferences(ctx, userId, inbound.PreferencesCommand{
			Estimate: inbound.EstimatePreferencesCommand{
				ContributionUsd:       doc.Estimate.ContributionUsd,
				Years:                 doc.Estimate.Years,
				YieldMode:             doc.Estimate.YieldMode,
				CustomYieldPct:        doc.Estimate.CustomYieldPct,
				MilestonesUsd:         doc.Estimate.MilestonesUsd,
				InflationPct:          doc.Estimate.InflationPct,
				ContributionGrowthPct: doc.Estimate.ContributionGrowthPct,
			},
			AutoSnapshot:  doc.AutoSnapshot,
			DefaultView:   doc.DefaultView,
			HistoryPeriod: doc.HistoryPeriod,
			Language:      doc.Language,
			ArsFxRate:     doc.ArsFxRate,
		})
		if err != nil {
			return nil, dto.PreferencesDocument{}, toolError(ctx, err)
		}
		return nil, toPreferencesDocument(saved), nil
	})
}

type preparedCreateItem struct {
	item      CreateHoldingItem
	mode      model.PricingMode
	moneyVal  model.Money
	qty       decimal.Decimal
	instInput *inbound.InstrumentInput
	instModel *model.Instrument
}

func validateMCPInstrument(prefix string, in InstrumentInput) (inbound.InstrumentInput, model.Instrument, []appErrors.ValidationError) {
	field := func(sub string) string {
		if prefix == "" {
			return "instrument." + sub
		}
		return prefix + ".instrument." + sub
	}

	var errs []appErrors.ValidationError
	kind, err := model.ParseAssetKind(in.Kind)
	if err != nil {
		errs = append(errs, appErrors.ValidationError{Field: field("kind"), Message: err.Error()})
	}
	sym, err := model.NormalizeSymbol(in.Symbol)
	if err != nil {
		errs = append(errs, appErrors.ValidationError{Field: field("symbol"), Message: err.Error()})
	}
	ccy, err := model.ParseQuoteCurrency(in.QuoteCurrency)
	if err != nil {
		errs = append(errs, appErrors.ValidationError{Field: field("quoteCurrency"), Message: err.Error()})
	}
	if in.PricingUnit != 0 && in.PricingUnit != 1 && in.PricingUnit != 100 {
		errs = append(errs, appErrors.ValidationError{Field: field("pricingUnit"), Message: model.ErrInvalidPricingUnit.Error()})
	}
	var fxPtr *model.FXRateType
	if in.FxRate != nil && strings.TrimSpace(*in.FxRate) != "" {
		r, err := model.ParseFXRateType(*in.FxRate)
		if err != nil {
			errs = append(errs, appErrors.ValidationError{Field: field("fxRate"), Message: err.Error()})
		} else {
			fxPtr = &r
		}
	}

	cmdInput := inbound.InstrumentInput{
		Kind:          in.Kind,
		Symbol:        in.Symbol,
		QuoteCurrency: in.QuoteCurrency,
		PricingUnit:   in.PricingUnit,
		FxRate:        in.FxRate,
	}
	if len(errs) > 0 {
		return cmdInput, model.Instrument{}, errs
	}
	instModel, err := model.NewInstrument(kind, sym, ccy, in.PricingUnit, fxPtr)
	if err != nil {
		errs = append(errs, appErrors.ValidationError{Field: field("symbol"), Message: err.Error()})
		return cmdInput, model.Instrument{}, errs
	}
	return cmdInput, instModel, nil
}

// previewDryRunTotal sums MANUAL items and live-values MARKET items when deps.Market is wired,
// falling back to each item's valueUsd if a live quote is unavailable.
func previewDryRunTotal(
	ctx context.Context,
	deps Dependencies,
	userId model.UserId,
	items []preparedCreateItem,
) decimal.Decimal {
	total := decimal.Zero
	var (
		marketIdx []int
		keys      []model.InstrumentKey
		seenKey   = make(map[model.InstrumentKey]bool)
		needFX    bool
	)
	for i, p := range items {
		if p.mode != model.PricingModeMarket || p.instModel == nil || deps.Market == nil {
			total = total.Add(p.moneyVal.Amount())
			continue
		}
		marketIdx = append(marketIdx, i)
		inst := *p.instModel
		if inst.Kind == model.AssetKindFX {
			if strings.EqualFold(inst.Symbol, model.CurrencyARS) {
				needFX = true
			}
			continue
		}
		if inst.QuoteCurrency == model.CurrencyARS || inst.Kind.IsBYMA() {
			needFX = true
		}
		k := inst.Key()
		if !seenKey[k] {
			seenKey[k] = true
			keys = append(keys, k)
		}
	}
	if len(marketIdx) == 0 {
		return total
	}

	pref := model.ArsFxRateAuto
	if deps.Preferences != nil {
		if prefs, err := deps.Preferences.GetPreferences(ctx, userId); err == nil && prefs.ArsFxRate != "" {
			pref = prefs.ArsFxRate
		}
	}

	quotesByKey := make(map[model.InstrumentKey]model.Quote, len(keys))
	var fxRates model.FXRates
	haveFX := false
	if len(keys) > 0 {
		if res, err := deps.Market.GetQuotes(ctx, keys, nil, false); err == nil {
			for _, rq := range res.Quotes {
				quotesByKey[rq.Key] = model.Quote{
					Key:      rq.Key,
					Price:    rq.Price,
					Currency: rq.Currency,
					Source:   rq.Source,
					QuotedAt: rq.QuotedAt,
					Stale:    rq.Stale,
				}
			}
			if res.FXRates != nil {
				fxRates = *res.FXRates
				haveFX = true
			}
		}
	}
	if needFX && !haveFX {
		if fx, err := deps.Market.GetFXRates(ctx, false); err == nil {
			fxRates = fx
		}
	}

	now := time.Now().UTC()
	for _, idx := range marketIdx {
		p := items[idx]
		qty := p.qty
		inst := *p.instModel
		tmp := model.Holding{
			PricingMode: model.PricingModeMarket,
			Quantity:    &qty,
			Instrument:  &inst,
			Value:       p.moneyVal,
		}
		var qPtr *model.Quote
		if q, ok := quotesByKey[inst.Key()]; ok {
			qCopy := q
			qPtr = &qCopy
		}
		valued, _ := domainService.ValuateHolding(tmp, qPtr, fxRates, pref, now)
		total = total.Add(valued.Value.Amount())
	}
	return total
}

