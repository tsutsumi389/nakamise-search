// server は search を起動する。
package main

import (
	"context"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1/catalogv1connect"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1/searchv1connect"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/client"
	"github.com/tsutsumi389/nakamise-service-kit/config"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-search/db"
	"github.com/tsutsumi389/nakamise-search/internal/search"
)

// synonymInterval は、ほかの台で足された言い換えを読み直す間隔。
const synonymInterval = 30 * time.Second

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
		return setup(a, time.Minute, catalog)
	})
}

// setup はAPI、イベントの処理、定期処理を組み立てる。
func setup(a *app.App, interval time.Duration, catalog search.Catalog) error {
	search.Load()
	a.Server.Handle(func(opts ...connect.HandlerOption) (string, http.Handler) {
		return searchv1connect.NewSearchServiceHandler(&search.Handler{DB: a.DB}, opts...)
	})
	words := &search.WordHandler{DB: a.DB}
	a.Server.Handle(func(opts ...connect.HandlerOption) (string, http.Handler) {
		return searchv1connect.NewWordServiceHandler(words, opts...)
	})
	a.Go(func(ctx context.Context) error { return words.Run(ctx, synonymInterval, a.Log) })
	sub := event.NewSubscriber(a.Name, a.DB, a.JS, a.Log)
	search.Subscribe(sub)
	a.Go(sub.Run)
	r := &search.Refresher{DB: a.DB, Catalog: catalog, Interval: interval, Log: a.Log}
	a.Go(r.Run)
	return nil
}
