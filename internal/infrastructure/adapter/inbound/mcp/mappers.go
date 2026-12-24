package mcp

import (
	"encoding/base64"
	"strings"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/application/dto"
	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/inbound"
	appErrors "github.com/GM-Tomas/base_project_go/internal/errors"
	"github.com/shopspring/decimal"
)

const (
	maxHoldingValueUsd        = 1e15
	maxInterestRatePct        = 200.0
	maxMonthlyContributionUsd = 1000000000.0
	defaultMovementsLimit     = 50
	maxMovementsLimit         = 200
	maxBatchHoldings          = 100
	dateLayout                = "2006-01-02"
	noon                      = 12 * time.Hour
)

var defaultEstimateMilestones = []float64{150000.0, 250000.0}

func inRange(v, min, max float64) bool {
	return v >= min && v <= max
}

func validReturn(v float64) bool {
	_, err := model.NewExpectedReturnPct(v)
	return err == nil
}

func parseWhen(raw string, dayTime time.Duration) (time.Time, bool) {
	if day, err := time.Parse(dateLayout, raw); err == nil {
		return day.Add(dayTime), true
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	return at.UTC(), err == nil
}

func parseBounds(fromRaw, toRaw string) (from, to *time.Time, errs []appErrors.ValidationError) {
	if strings.TrimSpace(fromRaw) != "" {
		at, ok := parseWhen(strings.TrimSpace(fromRaw), 0)
		if !ok {
			errs = append(errs, appErrors.ValidationError{
				Field:   "from",
				Message: "from must be a date (YYYY-MM-DD) or a date and time (RFC 3339)",
			})
		} else {
			from = &at
		}
	}
	if strings.TrimSpace(toRaw) != "" {
		at, ok := parseWhen(strings.TrimSpace(toRaw), 24*time.Hour-time.Nanosecond)
		if !ok {
			errs = append(errs, appErrors.ValidationError{
				Field:   "to",
				Message: "to must be a date (YYYY-MM-DD) or a date and time (RFC 3339)",
			})
		} else {
			to = &at
		}
	}
	return from, to, errs
}

func encodeCursor(c model.MovementCursor) string {
	raw := c.OccurredAt.UTC().Format(time.RFC3339Nano) + "|" + c.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + c.Id.String()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(s string) (model.MovementCursor, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return model.MovementCursor{}, false
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 3 {
		return model.MovementCursor{}, false
	}
	occurredAt, err1 := time.Parse(time.RFC3339Nano, parts[0])
	createdAt, err2 := time.Parse(time.RFC3339Nano, parts[1])
	id, err3 := model.ParseMovementId(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return model.MovementCursor{}, false
	}
	return model.MovementCursor{OccurredAt: occurredAt, CreatedAt: createdAt, Id: id}, true
}

func optionalFloat(d *decimal.Decimal) *float64 {
	if d == nil {
		return nil
	}
	f := d.InexactFloat64()
	return &f
}

func optionalUsd(m *model.Money) *float64 {
	if m == nil {
		return nil
	}
	v := m.Float64()
	return &v
}

func optionalText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toHoldingResponse(h model.Holding) dto.HoldingResponse {
	res := dto.HoldingResponse{
		Id:                 h.Id.String(),
		Name:               h.Name,
		AssetClass:         h.AssetClass.Value(),
		Platform:           h.Platform.Value(),
		ValueUsd:           h.Value.Float64(),
		PricingMode:        string(h.EffectivePricingMode()),
		Quantity:           optionalFloat(h.Quantity),
		ExpectedReturnPct:  optionalFloat(h.ExpectedReturnPct),
		EffectiveReturnPct: optionalFloat(h.EffectiveReturnPct()),
		CreatedAt:          h.CreatedAt,
		UpdatedAt:          h.UpdatedAt,
	}
	if h.Instrument != nil {
		inst := &dto.InstrumentDTO{
			Kind:          string(h.Instrument.Kind),
			Symbol:        h.Instrument.Symbol,
			QuoteCurrency: h.Instrument.QuoteCurrency,
			PricingUnit:   h.Instrument.PricingUnit,
		}
		if h.Instrument.FxRate != nil {
			s := string(*h.Instrument.FxRate)
			inst.FxRate = &s
		}
		res.Instrument = inst
	}
	if h.LiveQuote != nil {
		lq := &dto.HoldingQuoteDTO{
			UnitPrice:     h.LiveQuote.UnitPrice.InexactFloat64(),
			QuoteCurrency: h.LiveQuote.QuoteCurrency,
			UnitPriceUsd:  h.LiveQuote.UnitPriceUsd.InexactFloat64(),
			FxRateValue:   optionalFloat(h.LiveQuote.FxRateValue),
			ChangePct:     optionalFloat(h.LiveQuote.ChangePct),
			Source:        h.LiveQuote.Source,
			QuotedAt:      h.LiveQuote.QuotedAt,
			Stale:         h.LiveQuote.Stale,
		}
		if h.LiveQuote.FxRateUsed != nil {
			s := string(*h.LiveQuote.FxRateUsed)
			lq.FxRateUsed = &s
		}
		res.LiveQuote = lq
	}
	return res
}

func toDebtResponse(v inbound.DebtView) dto.DebtResponse {
	d := v.Debt
	res := dto.DebtResponse{
		Id:                d.Id.String(),
		Name:              d.Name,
		Lender:            optionalText(d.Lender),
		Kind:              string(d.Kind),
		BalanceUsd:        d.Balance.Float64(),
		MonthlyPaymentUsd: optionalUsd(d.MonthlyPayment),
		DueDay:            d.DueDay,
		Notes:             optionalText(d.Notes),
		CreatedAt:         d.CreatedAt,
		UpdatedAt:         d.UpdatedAt,
		Payoff: dto.DebtPayoffResponse{
			Status:           string(v.Payoff.Status),
			Months:           v.Payoff.Months,
			PayoffMonth:      v.Payoff.PayoffMonth,
			TotalInterestUsd: optionalUsd(v.Payoff.TotalInterest),
		},
	}
	if d.InterestRatePct != nil {
		rate := d.InterestRatePct.InexactFloat64()
		res.InterestRatePct = &rate
	}
	return res
}

func toMovementHoldingResponse(ref *model.HoldingRef, exists bool) *dto.MovementHoldingResponse {
	if ref == nil {
		return nil
	}
	return &dto.MovementHoldingResponse{
		Id:         ref.Id.String(),
		Name:       ref.Name,
		Platform:   ref.Platform.Value(),
		AssetClass: ref.AssetClass.Value(),
		Exists:     exists,
	}
}

func toMovementDebtResponse(ref *model.DebtRef, exists bool) *dto.MovementDebtResponse {
	if ref == nil {
		return nil
	}
	return &dto.MovementDebtResponse{
		Id:     ref.Id.String(),
		Name:   ref.Name,
		Lender: optionalText(ref.Lender),
		Exists: exists,
	}
}

func toMovementResponse(view inbound.MovementView) dto.MovementResponse {
	m := view.Movement
	res := dto.MovementResponse{
		Id:               m.Id.String(),
		Kind:             string(m.Kind),
		OccurredAt:       m.OccurredAt,
		CreatedAt:        m.CreatedAt,
		AmountUsd:        m.Amount.Float64(),
		Holding:          toMovementHoldingResponse(m.Holding, view.HoldingExists),
		ToHolding:        toMovementHoldingResponse(m.ToHolding, view.ToHoldingExists),
		Debt:             toMovementDebtResponse(m.Debt, view.DebtExists),
		PreviousValueUsd: optionalUsd(m.PreviousValue),
		NewValueUsd:      optionalUsd(m.NewValue),
		Revertible:       view.Revertible,
	}
	if m.Kind == model.MovementTransfer {
		res.FeeUsd = optionalUsd(&m.Fee)
	}
	if m.Note != "" {
		note := m.Note
		res.Note = &note
	}
	return res
}

func toPlatformResponse(p model.Platform) dto.PlatformResponse {
	return dto.PlatformResponse{
		Id:            model.PlatformId(p.Key),
		Name:          p.Name.Value(),
		Type:          p.Type.Value(),
		AvatarText:    p.AvatarText,
		Color:         dto.ColorOf(p.Color),
		TextColor:     dto.ColorOf(p.TextColor),
		HoldingsCount: p.Count,
		ValueUsd:      p.Value.Float64(),
		CreatedAt:     p.CreatedAt,
	}
}

func toAssetClassResponse(c inbound.AssetClassView) dto.AssetClassResponse {
	return dto.AssetClassResponse{
		Id:                model.AssetClassId(c.Name),
		Name:              c.Name.Value(),
		Color:             dto.ColorOf(c.Color),
		Liquid:            c.Liquid,
		ExpectedReturnPct: optionalFloat(c.ExpectedReturnPct),
		IsDefault:         c.IsDefault,
		HoldingsCount:     c.HoldingsCount,
		ValueUsd:          c.Value.Float64(),
	}
}

func toAvailableAssetClassesResponse(res inbound.AvailableAssetClasses) dto.AvailableAssetClassesResponse {
	classes := make([]dto.AssetClassResponse, len(res.Classes))
	for i, c := range res.Classes {
		classes[i] = toAssetClassResponse(c)
	}
	defaults := res.Defaults
	if defaults == nil {
		defaults = []string{}
	}
	inUse := res.InUse
	if inUse == nil {
		inUse = []string{}
	}
	all := res.All
	if all == nil {
		all = []string{}
	}
	return dto.AvailableAssetClassesResponse{
		Defaults: defaults,
		InUse:    inUse,
		All:      all,
		Classes:  classes,
	}
}

func toSnapshotResponse(s model.NetWorthSnapshot) dto.SnapshotResponse {
	res := dto.SnapshotResponse{
		Id:            s.Id.String(),
		CapturedAt:    s.CapturedAt,
		TotalValueUsd: s.TotalValue.Float64(),
		AssetsUsd:     s.Assets.Float64(),
		DebtsUsd:      s.Debts.Float64(),
		Source:        string(s.Source),
	}
	if res.Source == "" {
		res.Source = string(model.SnapshotAuto)
	}
	if s.Note != "" {
		note := s.Note
		res.Note = &note
	}
	return res
}

func toProjectionResponse(result inbound.ProjectionResult) dto.ProjectionResponse {
	seriesRes := make([]dto.ProjectionPointResponse, len(result.Series))
	for i, pt := range result.Series {
		seriesRes[i] = dto.ProjectionPointResponse{
			Year:                pt.Year,
			FutureValueUsd:      pt.FutureValue.Float64(),
			TotalContributedUsd: pt.TotalContributed.Float64(),
			InterestEarnedUsd:   pt.InterestEarned.Float64(),
			DebtBalanceUsd:      pt.DebtBalance.Float64(),
			NetWorthUsd:         pt.NetWorth.Float64(),
			RealFutureValueUsd:  pt.RealFutureValue.Float64(),
			RealNetWorthUsd:     pt.RealNetWorth.Float64(),
		}
	}
	milestonesRes := make([]dto.MilestoneResponse, len(result.Milestones))
	for i, m := range result.Milestones {
		milestonesRes[i] = dto.MilestoneResponse{
			AmountUsd:      m.Amount.Float64(),
			Status:         string(m.Status),
			MonthsRequired: m.MonthsRequired,
			TargetMonth:    m.TargetMonth,
		}
	}
	return dto.ProjectionResponse{
		PrincipalUsd:           result.Principal.Float64(),
		DebtsUsd:               result.Debts.Float64(),
		MonthlyContributionUsd: result.MonthlyContribution.Float64(),
		AnnualYieldPct:         result.AnnualYieldPct.InexactFloat64(),
		YieldSource:            string(result.YieldSource),
		PortfolioYieldPct:      optionalFloat(result.PortfolioYieldPct),
		InflationPct:           result.InflationPct.InexactFloat64(),
		ContributionGrowthPct:  result.ContributionGrowthPct.InexactFloat64(),
		Years:                  result.Years,
		Series:                 seriesRes,
		Milestones:             milestonesRes,
	}
}

func toPreferencesDocument(p model.Preferences) dto.PreferencesDocument {
	e := p.Estimate
	milestones := make([]float64, len(e.Milestones))
	for i, m := range e.Milestones {
		milestones[i] = m.Float64()
	}
	return dto.PreferencesDocument{
		Estimate: dto.EstimatePreferencesDocument{
			ContributionUsd:       e.Contribution.Float64(),
			Years:                 e.Years,
			YieldMode:             string(e.YieldMode),
			CustomYieldPct:        e.CustomYieldPct.InexactFloat64(),
			MilestonesUsd:         milestones,
			InflationPct:          e.InflationPct.InexactFloat64(),
			ContributionGrowthPct: e.ContributionGrowthPct.InexactFloat64(),
		},
		AutoSnapshot:  string(p.AutoSnapshot),
		DefaultView:   string(p.DefaultView),
		HistoryPeriod: string(p.HistoryPeriod),
		Language:      string(p.Language),
		ArsFxRate:     string(p.ArsFxRate),
	}
}
