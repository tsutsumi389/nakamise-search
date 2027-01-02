package search

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	inventoryv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/inventory/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	sellerv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/seller/v1"
	supportv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/support/v1"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

// Subscribe は、商品、在庫、店舗、注文、評価を写すイベントを登録する。
// 届く順番が前後しても、番号の大きいほうだけが残る。
func Subscribe(s *event.Subscriber) {
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *catalogv1.ProductChanged) error {
		return saveProduct(ctx, store.New(tx), m, e)
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *inventoryv1.StockChanged) error {
		return saveStock(ctx, store.New(tx), m, e)
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, _ event.Meta, e *supportv1.ProductRatingChanged) error {
		return store.New(tx).SetRating(ctx, store.SetRatingParams{ProductID: e.GetProductId(), Revision: e.GetRevision(), ReviewCount: e.GetReviewCount(), RatingSum: e.GetRatingSum()})
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *orderv1.OrderConfirmed) error {
		for _, so := range e.GetSellerOrders() {
			for _, l := range so.GetLines() {
				if err := store.New(tx).AddPurchase(ctx, store.AddPurchaseParams{OrderID: e.GetOrderId(), ProductID: l.GetProductId(), Units: l.GetQuantity(), BoughtAt: m.OccurredAt}); err != nil {
					return err
				}
			}
		}
		return nil
	})

	active := func(ctx context.Context, tx pgx.Tx, m event.Meta, active bool, revision int64) error {
		return store.New(tx).SetShopActive(ctx, store.SetShopActiveParams{ShopID: m.ShopID, Active: active, Revision: revision})
	}
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *sellerv1.ShopApproved) error {
		if err := rename(ctx, store.New(tx), m.ShopID, e.GetName(), e.GetRevision()); err != nil {
			return err
		}
		return active(ctx, tx, m, true, e.GetRevision())
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *sellerv1.ShopRenamed) error {
		return rename(ctx, store.New(tx), m.ShopID, e.GetName(), e.GetRevision())
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *sellerv1.ShopSuspended) error {
		return active(ctx, tx, m, false, e.GetRevision())
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *sellerv1.ShopResumed) error {
		return active(ctx, tx, m, true, e.GetRevision())
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *sellerv1.ShopClosed) error {
		return active(ctx, tx, m, false, e.GetRevision())
	})
}

func saveStock(ctx context.Context, q *store.Queries, m event.Meta, e *inventoryv1.StockChanged) error {
	if err := q.LockSku(ctx, e.GetSkuId()); err != nil {
		return err
	}
	if err := q.SetStock(ctx, store.SetStockParams{SkuID: e.GetSkuId(), Available: e.GetAvailable(), Revision: e.GetRevision()}); err != nil {
		return err
	}
	// 商品がまだ届いていなければ空。届いたときに saveProduct が写す。
	ids, err := q.FindSkuProduct(ctx, e.GetSkuId())
	if err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := q.LockProduct(ctx, id); err != nil {
			return err
		}
		if err := q.RefreshInStock(ctx, store.RefreshInStockParams{ID: id, ChangedAt: m.OccurredAt}); err != nil {
			return err
		}
	}
	return nil
}

func saveProduct(ctx context.Context, q *store.Queries, m event.Meta, e *catalogv1.ProductChanged) error {
	c := e.GetContent()
	p := store.SaveProductParams{
		ID: e.GetProductId(), ShopID: m.ShopID, Revision: e.GetRevision(), Published: e.GetStatus() == catalogv1.ProductStatus_PRODUCT_STATUS_PUBLISHED,
		Name: c.GetName(), Description: c.GetDescription(), CategoryID: c.GetCategoryId(), OptionNames: optionNames(c.GetOptions()), UpdatedAt: m.OccurredAt,
	}
	if urls := c.GetImageUrls(); len(urls) > 0 {
		p.ImageUrl = urls[0]
	}
	for _, s := range e.GetSkus() {
		if s.GetActive() {
			if p.MinPriceYen == 0 || s.GetPriceYen() < p.MinPriceYen {
				p.MinPriceYen = s.GetPriceYen()
			}
			p.MaxPriceYen = max(p.MaxPriceYen, s.GetPriceYen())
		}
	}
	if err := q.LockIndex(ctx); err != nil {
		return err
	}
	var skuIDs []string
	for _, s := range e.GetSkus() {
		skuIDs = append(skuIDs, s.GetId())
	}
	slices.Sort(skuIDs)
	for _, id := range skuIDs {
		if err := q.LockSku(ctx, id); err != nil {
			return err
		}
	}
	if n, err := q.SaveProduct(ctx, p); err != nil || n == 0 {
		return err
	}
	for _, s := range e.GetSkus() {
		if err := q.SaveSku(ctx, store.SaveSkuParams{ID: s.GetId(), ProductID: p.ID, Active: s.GetActive(), Name: s.GetName()}); err != nil {
			return err
		}
	}
	if err := q.RefreshInStock(ctx, store.RefreshInStockParams{ID: p.ID, ChangedAt: m.OccurredAt}); err != nil {
		return err
	}
	return index(ctx, q, p.ID)
}

// optionNames は、選択肢の名前と、選ぶものの名前を返す。店舗の案内の文は、探す対象にしない。
func optionNames(options []*catalogv1.ProductOption) []string {
	res := []string{}
	for _, o := range options {
		res = append(res, o.GetName())
		for _, c := range o.GetChoices() {
			res = append(res, c.GetName())
		}
	}
	return res
}

func rename(ctx context.Context, q *store.Queries, shopID, name string, revision int64) error {
	if err := q.LockIndex(ctx); err != nil {
		return err
	}
	n, err := q.SetShopName(ctx, store.SetShopNameParams{ShopID: shopID, Name: name, NameRevision: revision})
	if err != nil || n == 0 {
		return err
	}
	ids, err := q.ListShopProducts(ctx, shopID)
	if err != nil {
		return err
	}
	return index(ctx, q, ids...)
}

// index は、商品、種類、選択肢、店舗、カテゴリの名前から、探すための文を作り直す。先に LockIndex で占有しておく。
func index(ctx context.Context, q *store.Queries, productIDs ...string) error {
	rows, err := q.ListCategories(ctx)
	if err != nil {
		return err
	}
	categories := newTree(rows)
	for _, id := range productIDs {
		p, err := q.LockProduct(ctx, id)
		if err != nil {
			return err
		}
		shop, err := q.GetShopName(ctx, p.ShopID)
		if err != nil {
			return err
		}
		skus, err := q.ListSkuNames(ctx, id)
		if err != nil {
			return err
		}
		d := document{name: p.Name, description: p.Description, labels: slices.Concat(skus, p.OptionNames, []string{shop})}
		var categoryNames []string
		for _, c := range categories.path(p.CategoryID) {
			categoryNames = append(categoryNames, c.Name)
		}
		d.labels = append(d.labels, categoryNames...)
		if err := q.DeleteWords(ctx, id); err != nil {
			return err
		}
		if err := q.AddWords(ctx, vocabulary(id, slices.Concat([]string{p.Name}, p.OptionNames, categoryNames))); err != nil {
			return err
		}
		full := d.full()
		if err := q.SetText(ctx, store.SetTextParams{
			ID: id, NameText: normalize(p.Name), FullText: full, Tokens: append(gramsOf(full), d.nameTokens()...), TextVersion: textVersion,
			GiftServices: giftServices(p.OptionNames),
		}); err != nil {
			return err
		}
	}
	return nil
}
