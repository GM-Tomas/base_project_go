package mongo

import (
	"context"
	"errors"
	"time"

	"github.com/GM-Tomas/base_project_go/internal/domain/model"
	"github.com/GM-Tomas/base_project_go/internal/domain/port/outbound"
	"github.com/shopspring/decimal"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const fxRatesCacheDocID = "FX:ARG_RATES"

type priceCacheDoc struct {
	ID        string    `bson:"_id"` // "KIND:SYMBOL"
	Kind      string    `bson:"kind"`
	Symbol    string    `bson:"symbol"`
	Price     string    `bson:"price"`
	Currency  string    `bson:"currency"`
	ChangePct string    `bson:"change_pct,omitempty"`
	Source    string    `bson:"source"`
	QuotedAt  time.Time `bson:"quoted_at"`
	UpdatedAt time.Time `bson:"updated_at"`
}

type fxRateEntryDoc struct {
	Buy       string    `bson:"buy"`
	Sell      string    `bson:"sell"`
	Mid       string    `bson:"mid"`
	UpdatedAt time.Time `bson:"updated_at"`
	Source    string    `bson:"source"`
}

type fxRatesCacheDoc struct {
	ID        string          `bson:"_id"`
	Blue      *fxRateEntryDoc `bson:"blue,omitempty"`
	Mep       *fxRateEntryDoc `bson:"mep,omitempty"`
	Ccl       *fxRateEntryDoc `bson:"ccl,omitempty"`
	Oficial   *fxRateEntryDoc `bson:"oficial,omitempty"`
	Cripto    *fxRateEntryDoc `bson:"cripto,omitempty"`
	Mayorista *fxRateEntryDoc `bson:"mayorista,omitempty"`
	Tarjeta   *fxRateEntryDoc `bson:"tarjeta,omitempty"`
	Source    string          `bson:"source"`
	UpdatedAt time.Time       `bson:"updated_at"`
}

// MongoPriceCacheRepository stores only actively queried quotes and Argentine FX rates in MongoDB so
// serverless cold starts share warm market data and retain a stale fallback if an upstream API drops.
type MongoPriceCacheRepository struct {
	coll  *mongo.Collection
	clock func() time.Time
}

func NewMongoPriceCacheRepository(db *MongoDB) *MongoPriceCacheRepository {
	return &MongoPriceCacheRepository{
		coll:  db.MarketPriceCache,
		clock: func() time.Time { return time.Now().UTC() },
	}
}

var _ outbound.PriceCacheRepository = (*MongoPriceCacheRepository)(nil)

func (r *MongoPriceCacheRepository) GetQuotes(
	ctx context.Context,
	keys []model.InstrumentKey,
) (map[model.InstrumentKey]model.Quote, error) {
	out := make(map[model.InstrumentKey]model.Quote, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	ids := make([]string, len(keys))
	for i, k := range keys {
		ids[i] = k.String()
	}
	cursor, err := r.coll.Find(ctx, bson.M{"_id": bson.M{"$in": ids}})
	if err != nil {
		return nil, err
	}
	var docs []priceCacheDoc
	if err := cursor.All(ctx, &docs); err != nil {
		return nil, err
	}
	for _, doc := range docs {
		q, ok := mapDocToQuote(doc)
		if ok {
			out[q.Key] = q
		}
	}
	return out, nil
}

func (r *MongoPriceCacheRepository) UpsertQuotes(ctx context.Context, quotes []model.Quote) error {
	if len(quotes) == 0 {
		return nil
	}
	now := r.clock()
	writes := make([]mongo.WriteModel, 0, len(quotes))
	for _, q := range quotes {
		doc := priceCacheDoc{
			ID:        q.Key.String(),
			Kind:      string(q.Key.Kind),
			Symbol:    q.Key.Symbol,
			Price:     q.Price.String(),
			Currency:  q.Currency,
			Source:    q.Source,
			QuotedAt:  q.QuotedAt.UTC(),
			UpdatedAt: now,
		}
		if q.ChangePct != nil {
			doc.ChangePct = q.ChangePct.String()
		}
		writes = append(writes, mongo.NewReplaceOneModel().
			SetFilter(bson.M{"_id": doc.ID}).
			SetReplacement(doc).
			SetUpsert(true))
	}
	_, err := r.coll.BulkWrite(ctx, writes, options.BulkWrite().SetOrdered(false))
	return err
}

func (r *MongoPriceCacheRepository) GetFXRates(ctx context.Context) (*model.FXRates, error) {
	var doc fxRatesCacheDoc
	err := r.coll.FindOne(ctx, bson.M{"_id": fxRatesCacheDocID}).Decode(&doc)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rates := model.FXRates{
		Blue:      mapDocToFXEntry(doc.Blue),
		Mep:       mapDocToFXEntry(doc.Mep),
		Ccl:       mapDocToFXEntry(doc.Ccl),
		Oficial:   mapDocToFXEntry(doc.Oficial),
		Cripto:    mapDocToFXEntry(doc.Cripto),
		Mayorista: mapDocToFXEntry(doc.Mayorista),
		Tarjeta:   mapDocToFXEntry(doc.Tarjeta),
		UpdatedAt: doc.UpdatedAt.UTC(),
		Source:    doc.Source,
	}
	return &rates, nil
}

func (r *MongoPriceCacheRepository) UpsertFXRates(ctx context.Context, rates model.FXRates) error {
	updatedAt := rates.UpdatedAt.UTC()
	if updatedAt.IsZero() {
		updatedAt = r.clock()
	}
	doc := fxRatesCacheDoc{
		ID:        fxRatesCacheDocID,
		Blue:      mapFXEntryToDoc(rates.Blue),
		Mep:       mapFXEntryToDoc(rates.Mep),
		Ccl:       mapFXEntryToDoc(rates.Ccl),
		Oficial:   mapFXEntryToDoc(rates.Oficial),
		Cripto:    mapFXEntryToDoc(rates.Cripto),
		Mayorista: mapFXEntryToDoc(rates.Mayorista),
		Tarjeta:   mapFXEntryToDoc(rates.Tarjeta),
		Source:    rates.Source,
		UpdatedAt: updatedAt,
	}
	_, err := r.coll.ReplaceOne(ctx, bson.M{"_id": fxRatesCacheDocID}, doc, options.Replace().SetUpsert(true))
	return err
}

func mapDocToQuote(doc priceCacheDoc) (model.Quote, bool) {
	kind, err := model.ParseAssetKind(doc.Kind)
	if err != nil {
		return model.Quote{}, false
	}
	sym, err := model.NormalizeSymbol(doc.Symbol)
	if err != nil {
		return model.Quote{}, false
	}
	px, err := decimal.NewFromString(doc.Price)
	if err != nil || px.IsNegative() {
		return model.Quote{}, false
	}
	q := model.Quote{
		Key:      model.InstrumentKey{Kind: kind, Symbol: sym},
		Price:    px,
		Currency: doc.Currency,
		Source:   doc.Source,
		QuotedAt: doc.QuotedAt.UTC(),
	}
	if doc.ChangePct != "" {
		if chg, err := decimal.NewFromString(doc.ChangePct); err == nil {
			q.ChangePct = &chg
		}
	}
	return q, true
}

func mapFXEntryToDoc(q *model.FXRateQuote) *fxRateEntryDoc {
	if q == nil {
		return nil
	}
	return &fxRateEntryDoc{
		Buy:       q.Buy.String(),
		Sell:      q.Sell.String(),
		Mid:       q.Mid.String(),
		UpdatedAt: q.UpdatedAt.UTC(),
		Source:    q.Source,
	}
}

func mapDocToFXEntry(doc *fxRateEntryDoc) *model.FXRateQuote {
	if doc == nil {
		return nil
	}
	buy, _ := decimal.NewFromString(doc.Buy)
	sell, _ := decimal.NewFromString(doc.Sell)
	mid, _ := decimal.NewFromString(doc.Mid)
	if !buy.IsPositive() && !sell.IsPositive() && !mid.IsPositive() {
		return nil
	}
	return &model.FXRateQuote{
		Buy:       buy,
		Sell:      sell,
		Mid:       mid,
		UpdatedAt: doc.UpdatedAt.UTC(),
		Source:    doc.Source,
	}
}
