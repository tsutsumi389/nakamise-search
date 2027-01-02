package search

import (
	"context"
	"uuid"

	"connectrpc.com/connect"
	searchv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

// defaultSitemapSize は、サイトマップの1つに載せる商品の数。決まりでは5万件までだが、1回の返事が大きくなりすぎないようにする。
const defaultSitemapSize = 10_000

// GetSitemap は、いま見せられる商品がある店舗とカテゴリと、商品の一覧の分け方を返す。
func (h *Handler) GetSitemap(ctx context.Context, _ *connect.Request[searchv1.GetSitemapRequest]) (*connect.Response[searchv1.GetSitemapResponse], error) {
	q := store.New(h.DB)
	res := &searchv1.GetSitemapResponse{}
	shops, err := q.ListOpenShops(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range shops {
		res.ShopIds = append(res.ShopIds, s.ShopID)
	}
	categories, err := q.ListCategories(ctx)
	if err != nil {
		return nil, err
	}
	open, err := q.ListOpenCategories(ctx)
	if err != nil {
		return nil, err
	}
	tree, listed := newTree(categories), map[string]bool{}
	for _, id := range open {
		for _, c := range tree.path(id) {
			listed[c.ID] = true
		}
	}
	for _, c := range categories {
		if listed[c.ID] {
			res.CategoryIds = append(res.CategoryIds, c.ID)
		}
	}
	if res.ProductPageTokens, err = q.ListSitemapStarts(ctx, int64(h.sitemapSize())); err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

// ListSitemapProducts は、page_token の商品から、サイトマップの1つ分を返す。
func (h *Handler) ListSitemapProducts(ctx context.Context, req *connect.Request[searchv1.ListSitemapProductsRequest]) (*connect.Response[searchv1.ListSitemapProductsResponse], error) {
	first := req.Msg.GetPageToken()
	if _, err := uuid.Parse(first); err != nil {
		return nil, invalid("page_token が正しくありません")
	}
	rows, err := store.New(h.DB).ListSitemapProducts(ctx, store.ListSitemapProductsParams{FirstID: first, MaxRows: int32(h.sitemapSize())})
	if err != nil {
		return nil, err
	}
	res := &searchv1.ListSitemapProductsResponse{}
	for _, r := range rows {
		p := &searchv1.SitemapProduct{ProductId: r.ID, ImageUrl: r.ImageUrl}
		if r.UpdatedAt.Valid {
			p.UpdatedAt = timestamppb.New(r.UpdatedAt.Time)
		}
		res.Products = append(res.Products, p)
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) sitemapSize() int {
	if h.SitemapSize > 0 {
		return h.SitemapSize
	}
	return defaultSitemapSize
}
