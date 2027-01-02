package search

import (
	"context"
	"log/slog"
	"time"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

const (
	popularFor = 90 * 24 * time.Hour
	keepFor    = 365 * 24 * time.Hour
	textBatch  = 200
)

// Catalog は、イベントでは届かない内容を取る先。
type Catalog interface {
	ListCategories(context.Context, *connect.Request[catalogv1.ListCategoriesRequest]) (*connect.Response[catalogv1.ListCategoriesResponse], error)
	GetPublicProduct(context.Context, *connect.Request[catalogv1.GetPublicProductRequest]) (*connect.Response[catalogv1.GetPublicProductResponse], error)
}

// Refresher は、イベントでは届かないカテゴリと、日ごとに変わる人気を新しくする。
// 前の版が作った文も、いまの決まりで作り直す。複数台で動かしてもよい。
type Refresher struct {
	DB       *pgxpool.Pool
	Catalog  Catalog
	Interval time.Duration
	Log      *slog.Logger
}

// Run は ctx が終わるまで続ける。
func (r *Refresher) Run(ctx context.Context) error {
	for {
		for _, step := range []struct {
			what string
			do   func(context.Context) error
		}{{"探すための文", r.texts}, {"カテゴリ", r.categories}, {"種類と選択肢の名前", r.names}, {"人気", r.popularity}, {"探された言葉の記録", r.searchedWords}} {
			if err := step.do(ctx); err != nil && ctx.Err() == nil {
				r.Log.WarnContext(ctx, step.what+"を新しくできませんでした。後でやり直します", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(r.Interval):
		}
	}
}

// texts は、古い決まりで作った文を作り直す。イベントの処理を長く止めないように、少しずつ行う。
func (r *Refresher) texts(ctx context.Context) error {
	for {
		var ids []string
		err := postgres.InTx(ctx, r.DB, func(tx pgx.Tx) (err error) {
			q := store.New(tx)
			if err := q.LockIndex(ctx); err != nil {
				return err
			}
			if ids, err = q.ListOldTextProducts(ctx, store.ListOldTextProductsParams{Version: textVersion, MaxRows: textBatch}); err != nil {
				return err
			}
			return index(ctx, q, ids...)
		})
		if err != nil || len(ids) < textBatch {
			return err
		}
	}
}

// names は、種類や選択肢の名前を持つ前に受け取った商品の名前を、catalog から取って埋める。
func (r *Refresher) names(ctx context.Context) error {
	ids, err := store.New(r.DB).ListProductsWithoutNames(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		res, err := r.Catalog.GetPublicProduct(ctx, connect.NewRequest(&catalogv1.GetPublicProductRequest{ProductId: id}))
		if connect.CodeOf(err) == connect.CodeNotFound {
			continue // 公開をやめた知らせが、まだ届いていない
		}
		if err != nil {
			return err
		}
		if err := postgres.InTx(ctx, r.DB, func(tx pgx.Tx) error {
			q := store.New(tx)
			if err := q.LockIndex(ctx); err != nil {
				return err
			}
			for _, s := range res.Msg.GetProduct().GetSkus() {
				if err := q.FillSkuName(ctx, store.FillSkuNameParams{ID: s.GetId(), Name: s.GetName()}); err != nil {
					return err
				}
			}
			if err := q.FillOptionNames(ctx, store.FillOptionNamesParams{ID: id, OptionNames: optionNames(res.Msg.GetProduct().GetContent().GetOptions())}); err != nil {
				return err
			}
			return index(ctx, q, id)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r *Refresher) categories(ctx context.Context) error {
	res, err := r.Catalog.ListCategories(ctx, connect.NewRequest(&catalogv1.ListCategoriesRequest{}))
	if err != nil {
		return err
	}
	return postgres.InTx(ctx, r.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.LockIndex(ctx); err != nil {
			return err
		}
		var changed int64
		for _, c := range res.Msg.GetCategories() {
			n, err := q.SetCategory(ctx, store.SetCategoryParams{ID: c.GetId(), Name: c.GetName(), ParentID: c.GetParentId()})
			if err != nil {
				return err
			}
			changed += n
		}
		if changed == 0 {
			return nil
		}
		ids, err := q.ListAllProducts(ctx)
		if err != nil {
			return err
		}
		return index(ctx, q, ids...)
	})
}

func (r *Refresher) popularity(ctx context.Context) error {
	q := store.New(r.DB)
	if err := q.DeleteOldPurchases(ctx, time.Now().Add(-keepFor)); err != nil {
		return err
	}
	return q.RefreshPopularity(ctx, time.Now().Add(-popularFor))
}

func (r *Refresher) searchedWords(ctx context.Context) error {
	return store.New(r.DB).DeleteOldSearchedWords(ctx, dayBefore(time.Now(), maxWordDays-1))
}
