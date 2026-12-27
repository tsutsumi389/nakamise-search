// server は search を起動する。
package main

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1/catalogv1connect"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1/searchv1connect"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/client"
	"github.com/tsutsumi389/nakamise-service-kit/config"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-search/db"
	"github.com/tsutsumi389/nakamise-search/internal/search"
)

func main() {
	app.Main("search", db.Migrations(), func(a *app.App) error {
		api, err := config.Require("API_URL")
		if err != nil {
			return err
		}
		tokens, err := config.Require("SERVICE_TOKEN_URL")
		if err != nil {
			return err
		}
		opts, err := client.Options(tokens)
		if err != nil {
			return err
		}
		catalog := catalogv1connect.NewCatalogServiceClient(client.NewHTTPClient(), api, opts)
		return setup(a, time.Minute, func(ctx context.Context) ([]*catalogv1.Category, error) {
			r, err := catalog.ListCategories(ctx, connect.NewRequest(&catalogv1.ListCategoriesRequest{}))
			if err != nil {
				return nil, err
			}
			return r.Msg.GetCategories(), nil
		})
	})
}

// setup はAPI、イベントの処理、定期処理を組み立てる。
func setup(a *app.App, interval time.Duration, categories func(context.Context) ([]*catalogv1.Category, error)) error {
	a.Server.Handle(func(opts ...connect.HandlerOption) (string, http.Handler) {
		return searchv1connect.NewSearchServiceHandler(&search.Handler{DB: a.DB}, opts...)
	})
	sub := event.NewSubscriber(a.Name, a.DB, a.JS, a.Log)
	search.Subscribe(sub)
	a.Go(sub.Run)
	r := &search.Refresher{DB: a.DB, Categories: categories, Interval: interval, Log: a.Log}
	a.Go(r.Run)
	return nil
}
