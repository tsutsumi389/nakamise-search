package search

import (
	"context"
	"slices"
	"strings"

	searchv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

// search は、c の言葉と p の絞り込みで商品を探し、見せる順のIDと、カテゴリごとの件数を返す。
func search(ctx context.Context, q *store.Queries, c condition, p store.SearchProductsParams) (store.SearchProductsRow, error) {
	p.Query, p.HasLongTerm, p.Terms, p.Alternatives, p.ProductNames = c.query, c.hasLongTerm, c.terms, c.alternatives, c.productNames
	return q.SearchProducts(ctx, p)
}

// hitsOf は、ids の順に、商品の中身を返す。
func hitsOf(ctx context.Context, q *store.Queries, ids []string) ([]*searchv1.ProductHit, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.ListProductsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	var res []*searchv1.ProductHit
	for _, r := range rows {
		res = append(res, toProto(store.ListRelatedProductsRow(r)))
	}
	return res, nil
}

// countMatches は、絞り込みを除いて、言葉に合う商品を most まで数える。
func countMatches(ctx context.Context, q *store.Queries, c condition, shopID string, most int32) (int64, error) {
	return q.CountMatches(ctx, store.CountMatchesParams{Query: c.query, HasLongTerm: c.hasLongTerm, Terms: c.terms, Alternatives: c.alternatives, ShopID: shopID, MaxRows: most})
}

// suggest は、terms に合う商品が1つもないときに、打ち間違いを直した言葉と、代わりに見せる商品を res に入れる。
// p は、見つからなかった検索の条件。絞り込みは、そのまま使う。
func suggest(ctx context.Context, q *store.Queries, res *searchv1.SearchProductsResponse, terms []string, p store.SearchProductsParams) error {
	var list []store.ListWordsRow
	var fixed, found []string
	for _, t := range terms {
		n, err := countMatches(ctx, q, conditionFor([]string{t}), p.ShopID, 1)
		if err != nil {
			return err
		}
		if n == 0 {
			if list == nil {
				if list, err = q.ListWords(ctx, store.ListWordsParams{ShopID: p.ShopID, MinLength: 2}); err != nil {
					return err
				}
			}
			if t = correct(t, list); t == "" {
				continue
			}
		}
		fixed = append(fixed, t)
		if isClear(t) {
			found = append(found, t)
		}
	}

	p.Sort, p.MaxRows, p.Skip = "relevance", maxSimilar, 0
	if len(fixed) == len(terms) {
		c := conditionFor(fixed)
		if n, err := countMatches(ctx, q, c, p.ShopID, 1); err != nil {
			return err
		} else if n > 0 {
			res.SuggestedQuery = strings.Join(fixed, " ")
			r, err := search(ctx, q, c, p)
			if err != nil {
				return err
			}
			res.SimilarProducts, err = hitsOf(ctx, q, r.ProductIds)
			return err
		}
	}

	// すべてに合う商品はないので、言葉ごとに探し、交互に並べる。
	lists := make([][]string, len(found))
	for i, t := range found {
		r, err := search(ctx, q, conditionFor([]string{t}), p)
		if err != nil {
			return err
		}
		lists[i] = r.ProductIds
	}
	var ids []string
	for place := range maxSimilar {
		for _, list := range lists {
			if place < len(list) && len(ids) < maxSimilar && !slices.Contains(ids, list[place]) {
				ids = append(ids, list[place])
			}
		}
	}
	var err error
	res.SimilarProducts, err = hitsOf(ctx, q, ids)
	return err
}
