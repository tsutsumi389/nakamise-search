package search

import (
	"context"
	"strings"

	searchv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

// search は、p の言葉の条件を c にする。
func (c condition) search(p store.SearchProductsParams) store.SearchProductsParams {
	p.Query, p.HasLongTerm, p.Terms, p.Names, p.Others, p.ProductNames = c.query, c.hasLongTerm, c.terms, c.names, c.others, c.productNames
	return p
}

// countMatches は、絞り込みを除いて、言葉に合う商品を most まで数える。
func countMatches(ctx context.Context, q *store.Queries, c condition, shopID string, most int32) (int64, error) {
	return q.CountMatches(ctx, store.CountMatchesParams{Query: c.query, HasLongTerm: c.hasLongTerm, Terms: c.terms, Names: c.names, Others: c.others, ShopID: shopID, MaxRows: most})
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
			rows, err := q.SearchProducts(ctx, c.search(p))
			for _, r := range rows {
				res.SimilarProducts = append(res.SimilarProducts, toProto(store.ListRelatedProductsRow(r)))
			}
			return err
		}
	}

	// すべてに合う商品はないので、言葉ごとに探し、交互に並べる。
	lists := make([][]store.SearchProductsRow, len(found))
	for i, t := range found {
		var err error
		if lists[i], err = q.SearchProducts(ctx, conditionFor([]string{t}).search(p)); err != nil {
			return err
		}
	}
	seen := map[string]bool{}
	for place := range maxSimilar {
		for _, rows := range lists {
			if place < len(rows) && !seen[rows[place].ID] && len(res.SimilarProducts) < maxSimilar {
				seen[rows[place].ID] = true
				res.SimilarProducts = append(res.SimilarProducts, toProto(store.ListRelatedProductsRow(rows[place])))
			}
		}
	}
	return nil
}
