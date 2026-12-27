package search

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

const (
	popularFor = 90 * 24 * time.Hour
	keepFor    = 365 * 24 * time.Hour
)

// Refresher は、イベントでは届かないカテゴリと、日ごとに変わる人気を新しくする。複数台で動かしてもよい。
type Refresher struct {
	DB         *pgxpool.Pool
	Categories func(context.Context) ([]*catalogv1.Category, error)
	Interval   time.Duration
	Log        *slog.Logger
}

// Run は ctx が終わるまで続ける。
func (r *Refresher) Run(ctx context.Context) error {
	for {
		for what, do := range map[string]func(context.Context) error{"カテゴリ": r.categories, "人気": r.popularity} {
			if err := do(ctx); err != nil && ctx.Err() == nil {
				r.Log.WarnContext(ctx, what+"を新しくできませんでした。後でやり直します", "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(r.Interval):
		}
	}
}

func (r *Refresher) categories(ctx context.Context) error {
	list, err := r.Categories(ctx)
	if err != nil {
		return err
	}
	return postgres.InTx(ctx, r.DB, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.LockIndex(ctx); err != nil {
			return err
		}
		var changed int64
		for _, c := range list {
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
