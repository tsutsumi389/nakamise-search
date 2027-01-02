package search

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"unicode/utf8"
	"uuid"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	searchv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

const (
	defaultPageSize = 24
	maxPageSize     = 100
	// 深いページほど遅くなるので、見られる件数を限る。
	maxSkip      = 5000
	maxQuery     = 200
	defaultLimit = 8
	maxLimit     = 20
	// おすすめと並べ方のもとにする商品と、まとめて取る商品の数。
	maxSeeds = 20
	maxBatch = 100
	// 続けて書いた言葉のままで見つかる商品がこれより少なければ、分けて探す。
	fewMatches = 8
	// 見つからなかったときに、代わりに見せる商品の数。
	maxSimilar = 8
)

var sorts = map[searchv1.SortOrder]string{
	searchv1.SortOrder_SORT_ORDER_NEWEST:     "newest",
	searchv1.SortOrder_SORT_ORDER_PRICE_ASC:  "price_asc",
	searchv1.SortOrder_SORT_ORDER_PRICE_DESC: "price_desc",
	searchv1.SortOrder_SORT_ORDER_POPULAR:    "popular",
	searchv1.SortOrder_SORT_ORDER_RATING:     "rating",
}

// searchTx は、商品を探す問い合わせを、毎回その条件に合わせて計画させる。
// 使い回しの計画では、条件のない一覧でも1件しか当たらないと見積もられ、商品が増えると何倍も遅くなる。
// 計画を機械語に直す時間は、短い検索では無駄になるので止める。選んだ商品の一覧は、ディスクに書き出さずに済む広さにする。
var searchTx = pgx.TxOptions{BeginQuery: "BEGIN READ ONLY; SET LOCAL plan_cache_mode = force_custom_plan; SET LOCAL jit = off; SET LOCAL work_mem = '16MB'"}

// wordTx は、言葉で探すときに、必ず索引を使わせる。
// 多くの商品に当たる言葉では、PostgreSQL は表を最初から読む計画を選ぶ。大きい tokens を1件ずつ読む時間を見積もらないので、何倍も遅くなる。
var wordTx = pgx.TxOptions{BeginQuery: searchTx.BeginQuery + "; SET LOCAL enable_seqscan = off"}

// Handler は SearchService の実装。
type Handler struct {
	DB *pgxpool.Pool
	// SitemapSize は、サイトマップの1つに載せる商品の数。0 なら既定の数。テストで小さくする。
	SitemapSize int
}

func (h *Handler) SearchProducts(ctx context.Context, req *connect.Request[searchv1.SearchProductsRequest]) (*connect.Response[searchv1.SearchProductsResponse], error) {
	m := req.Msg
	skip := 0
	if t := m.GetPageToken(); t != "" {
		n, err := strconv.Atoi(t)
		if err != nil || n < 0 || n > maxSkip {
			return nil, invalid("page_token が正しくありません")
		}
		skip = n
	}
	if utf8.RuneCountInString(m.GetQuery()) > maxQuery {
		return nil, invalid("探す言葉は200文字までです")
	}
	if m.GetMinPriceYen() < 0 || m.GetMaxPriceYen() < 0 || m.GetMinRatingX10() < 0 || m.GetMinRatingX10() > 50 {
		return nil, invalid("絞り込みの値が正しくありません")
	}
	gifts, err := giftNames(m.GetGiftServices())
	if err != nil {
		return nil, err
	}
	liked := m.GetLikedProductIds()
	if err := checkIDs("liked_product_ids", liked, maxSeeds); err != nil {
		return nil, err
	}
	size := int(m.GetPageSize())
	if size <= 0 {
		size = defaultPageSize
	}
	size = min(size, maxPageSize)

	terms := termsOf(m.GetQuery())
	c := conditionFor(terms)
	sort, ok := sorts[m.GetSort()]
	if !ok {
		sort = "newest"
		if c.query != "" || len(liked) > 0 {
			sort = "relevance"
		}
	}
	if sort != "relevance" {
		liked = nil // 選んだ並べ方は変えない
	}
	var under []string
	if m.GetCategoryId() != "" {
		rows, err := store.New(h.DB).ListCategories(ctx)
		if err != nil {
			return nil, err
		}
		under = newTree(rows).under(m.GetCategoryId())
	}
	var found store.SearchProductsRow
	next := false
	res := &searchv1.SearchProductsResponse{}
	tx := searchTx
	if c.query != "" {
		tx = wordTx
	}
	err = pgx.BeginTxFunc(ctx, h.DB, tx, func(tx pgx.Tx) (err error) {
		q := store.New(tx)
		if terms, err = chooseTerms(ctx, q, terms, m.GetShopId()); err != nil {
			return err
		}
		c = conditionFor(terms)
		params := store.SearchProductsParams{
			ByCategory: under != nil, CategoryIds: under, ShopID: m.GetShopId(), MinPrice: m.GetMinPriceYen(), MaxPrice: m.GetMaxPriceYen(),
			MinRating: int64(m.GetMinRatingX10()), InStockOnly: m.GetInStockOnly(), GiftServices: gifts, Sort: sort, MaxRows: int32(size + 1), Skip: int32(skip), LikedIds: liked,
		}
		if found, err = search(ctx, q, c, params); err != nil {
			return err
		}
		ids := found.ProductIds
		if len(ids) > size {
			ids, next = ids[:size], true
		}
		if res.Products, err = hitsOf(ctx, q, ids); err != nil {
			return err
		}
		if len(ids) > 0 || len(found.CategoryIds) > 0 || skip > 0 || c.query == "" {
			return nil
		}
		if n, err := countMatches(ctx, q, c, m.GetShopId(), 1); err != nil || n > 0 {
			return err // 絞り込みを外せば見つかる
		}
		return suggest(ctx, q, res, terms, params)
	})
	if err != nil {
		return nil, err
	}
	if next && skip+size <= maxSkip {
		res.NextPageToken = strconv.Itoa(skip + size)
	}
	for i, id := range found.CategoryIds {
		n := found.CategoryCounts[i]
		res.Categories = append(res.Categories, &searchv1.CategoryCount{CategoryId: id, Count: n})
		if under == nil || slices.Contains(under, id) {
			res.Total += n
		}
	}
	return connect.NewResponse(res), nil
}

// chooseTerms は、続けて書いた言葉を、そのままで見つかる商品が少なければ、分けた言葉にする。
// 絞り込みを変えるたびに探し方が変わらないよう、絞り込む前の数で決める。
func chooseTerms(ctx context.Context, q *store.Queries, terms []string, shopID string) ([]string, error) {
	parts := splitTerms(terms)
	if parts == nil {
		return terms, nil
	}
	n, err := countMatches(ctx, q, conditionFor(terms), shopID, fewMatches)
	if err != nil || n >= fewMatches {
		return terms, err
	}
	return parts, nil
}

func (h *Handler) ListRelatedProducts(ctx context.Context, req *connect.Request[searchv1.ListRelatedProductsRequest]) (*connect.Response[searchv1.ListRelatedProductsResponse], error) {
	if _, err := uuid.Parse(req.Msg.GetProductId()); err != nil {
		return nil, invalid("product_id が正しくありません")
	}
	rows, err := store.New(h.DB).ListRelatedProducts(ctx, store.ListRelatedProductsParams{ProductID: req.Msg.GetProductId(), MaxRows: limitOf(req.Msg.GetLimit())})
	if err != nil {
		return nil, err
	}
	res := &searchv1.ListRelatedProductsResponse{}
	for _, r := range rows {
		res.Products = append(res.Products, toProto(r))
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ListRecommendedProducts(ctx context.Context, req *connect.Request[searchv1.ListRecommendedProductsRequest]) (*connect.Response[searchv1.ListRecommendedProductsResponse], error) {
	ids, limit := req.Msg.GetProductIds(), limitOf(req.Msg.GetLimit())
	if err := checkIDs("product_ids", ids, maxSeeds); err != nil {
		return nil, err
	}
	res := &searchv1.ListRecommendedProductsResponse{}
	if len(ids) == 0 {
		rows, err := store.New(h.DB).ListPopularProducts(ctx, limit)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			res.Products = append(res.Products, toProto(store.ListRelatedProductsRow(r)))
		}
		return connect.NewResponse(res), nil
	}
	rows, err := store.New(h.DB).ListRecommendedProducts(ctx, store.ListRecommendedProductsParams{ProductIds: ids, MaxRows: limit})
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		res.Products = append(res.Products, toProto(store.ListRelatedProductsRow(r)))
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) BatchGetProducts(ctx context.Context, req *connect.Request[searchv1.BatchGetProductsRequest]) (*connect.Response[searchv1.BatchGetProductsResponse], error) {
	if err := checkIDs("product_ids", req.Msg.GetProductIds(), maxBatch); err != nil {
		return nil, err
	}
	rows, err := store.New(h.DB).ListProductsByIDs(ctx, req.Msg.GetProductIds())
	if err != nil {
		return nil, err
	}
	res := &searchv1.BatchGetProductsResponse{}
	for _, r := range rows {
		res.Products = append(res.Products, toProto(store.ListRelatedProductsRow(r)))
	}
	return connect.NewResponse(res), nil
}

func limitOf(n int32) int32 {
	if n <= 0 {
		return defaultLimit
	}
	return min(n, maxLimit)
}

func checkIDs(field string, ids []string, most int) error {
	if len(ids) > most {
		return invalid(field + " は" + strconv.Itoa(most) + "件までです")
	}
	for _, id := range ids {
		if _, err := uuid.Parse(id); err != nil {
			return invalid(field + " が正しくありません")
		}
	}
	return nil
}

func toProto(r store.ListRelatedProductsRow) *searchv1.ProductHit {
	p := &searchv1.ProductHit{
		ProductId: r.ID, ShopId: r.ShopID, ShopName: r.ShopName, Name: r.Name, CategoryId: r.CategoryID, ImageUrl: r.ImageUrl,
		MinPriceYen: r.MinPriceYen, MaxPriceYen: r.MaxPriceYen, InStock: r.InStock, ReviewCount: r.ReviewCount,
	}
	if r.ReviewCount > 0 {
		p.RatingX10 = int32((r.RatingSum*20 + r.ReviewCount) / (2 * r.ReviewCount)) // 四捨五入
	}
	return p
}

func invalid(msg string) error { return connect.NewError(connect.CodeInvalidArgument, errors.New(msg)) }
