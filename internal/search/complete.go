package search

import (
	"context"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	searchv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

const (
	maxTyping     = 100
	maxQueries    = 6
	maxCategories = 3
	maxShops      = 3
	maxProducts   = 4
)

// SuggestSearch は、入力の途中の文字から、候補を返す。
func (h *Handler) SuggestSearch(ctx context.Context, req *connect.Request[searchv1.SuggestSearchRequest]) (*connect.Response[searchv1.SuggestSearchResponse], error) {
	if utf8.RuneCountInString(req.Msg.GetQuery()) > maxTyping {
		return nil, invalid("入力の途中の文字は100文字までです")
	}
	res := &searchv1.SuggestSearchResponse{}
	terms := strings.Fields(fold(req.Msg.GetQuery()))
	if len(terms) == 0 || len(terms) > maxTerms {
		return connect.NewResponse(res), nil
	}
	err := pgx.BeginTxFunc(ctx, h.DB, wordTx, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := suggestQueries(ctx, q, res, terms); err != nil {
			return err
		}
		if err := suggestPlaces(ctx, q, res, typingOf(strings.Join(terms, ""))); err != nil {
			return err
		}
		// 入力した文字のままで見つからなければ、いちばん上の候補の商品を見せる。
		for _, query := range append([]string{strings.Join(terms, " ")}, res.GetQueries()...) {
			rows, err := q.SearchProducts(ctx, conditionOf(query).search(store.SearchProductsParams{Sort: "relevance", MaxRows: maxProducts}))
			if err != nil {
				return err
			}
			for _, r := range rows {
				res.Products = append(res.Products, toProto(store.ListRelatedProductsRow(r)))
			}
			if len(rows) > 0 {
				break
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

// typing は、入力の途中の言葉。
type typing struct {
	text    string // 文字のまま
	reading string // 読みの始まり。分からなければ空
}

func typingOf(s string) typing {
	h := hiragana(s)
	// 「てぬg」の g のように、まだかなになっていない文字を外す。
	kana := strings.TrimRight(h, "abcdefghijklmnopqrstuvwxyz")
	if kana == "" {
		// ローマ字だけの入力。「tenug」は「てぬ」まで読む。
		for n := len(h); n > 1 && kana == ""; n-- {
			// 3文字より短いものは kanaOf が読まないので、後ろに足して読む。
			if k, ok := kanaOf(h[:n] + "aaa"); ok && !strings.ContainsAny(h[n-1:n], "bcdfghjklmnpqrstvwxyz") {
				kana = strings.TrimSuffix(k, "あああ")
			}
		}
	}
	if allKana(kana) {
		return typing{text: s, reading: kana}
	}
	// 漢字の読みは、「手拭」で「手ぬぐい」を出すために使う。短いと、「名」で「波もよう」のような関係のない言葉に当たる。
	r := words().reading(s)
	if len([]rune(r)) < 3 {
		r = ""
	}
	return typing{text: s, reading: r}
}

// begins は、name か、その途中の言葉の、文字か読みが、入力の途中の言葉で始まるかを返す。「布もの 花川」は「はな」でも見つかる。
func (t typing) begins(name string) bool {
	parts := strings.Fields(fold(name))
	for i := range parts {
		rest := strings.Join(parts[i:], "")
		if strings.HasPrefix(normalize(rest), normalize(t.text)) || t.reading != "" && strings.HasPrefix(nameReading(rest), t.reading) {
			return true
		}
	}
	return false
}

// nameReadings は、一度調べた名前の読み。入力のたびに全店舗の読みを調べ直さないために覚える。
var nameReadings sync.Map

func nameReading(name string) string {
	if r, ok := nameReadings.Load(name); ok {
		return r.(string)
	}
	r := words().reading(name)
	nameReadings.Store(name, r)
	return r
}

var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// suggestQueries は、最後の言葉を補った候補を入れる。前の言葉と一緒に探して、見つかるものだけにする。
func suggestQueries(ctx context.Context, q *store.Queries, res *searchv1.SuggestSearchResponse, terms []string) error {
	before, last := terms[:len(terms)-1], typingOf(terms[len(terms)-1])
	p := store.ListWordsByPrefixParams{WordPattern: likeEscape.Replace(last.text) + "%", MaxRows: maxQueries}
	if last.reading != "" {
		p.ReadingPattern = likeEscape.Replace(last.reading) + "%"
	}
	if len(before) > 0 {
		p.MaxRows *= 3 // 一緒に探すと、見つからないものがある
	}
	list, err := q.ListWordsByPrefix(ctx, p)
	if err != nil {
		return err
	}
	for _, w := range list {
		if len(res.Queries) == maxQueries {
			break
		}
		query := slices.Concat(before, []string{w})
		if len(before) > 0 {
			if n, err := countMatches(ctx, q, conditionFor(query), "", 1); err != nil {
				return err
			} else if n == 0 {
				continue
			}
		}
		res.Queries = append(res.Queries, strings.Join(query, " "))
	}
	return nil
}

// suggestPlaces は、名前が合うカテゴリと店舗を入れる。
func suggestPlaces(ctx context.Context, q *store.Queries, res *searchv1.SuggestSearchResponse, t typing) error {
	rows, err := q.ListCategories(ctx)
	if err != nil {
		return err
	}
	categories := newTree(rows)
	rows = slices.DeleteFunc(rows, func(c store.Category) bool { return !t.begins(c.Name) })
	if len(rows) > 0 {
		open, err := q.ListOpenCategories(ctx)
		if err != nil {
			return err
		}
		for _, c := range rows {
			if len(res.Categories) < maxCategories && slices.ContainsFunc(categories.under(c.ID), func(id string) bool { return slices.Contains(open, id) }) {
				res.Categories = append(res.Categories, &searchv1.CategoryHit{CategoryId: c.ID, Name: c.Name})
			}
		}
	}
	shops, err := q.ListOpenShops(ctx)
	if err != nil {
		return err
	}
	for _, s := range shops {
		if len(res.Shops) < maxShops && t.begins(s.Name) {
			res.Shops = append(res.Shops, &searchv1.ShopHit{ShopId: s.ShopID, Name: s.Name})
		}
	}
	return nil
}
