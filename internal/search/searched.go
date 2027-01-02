package search

import (
	"context"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	searchv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1"
	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

const (
	// 長い文は、言葉ではなく、ほかから貼り付けたものが多いので残さない。
	maxRecorded     = 50
	maxWordsPerDay  = 10_000
	defaultWordDays = 30
	// 探された言葉の記録を残す日数。
	maxWordDays     = 90
	defaultWordPage = 50
	maxProductsNow  = 100
)

var jst = time.FixedZone("Asia/Tokyo", 9*60*60)

// dayBefore は、now の日本時間の日の、days 日前を返す。
func dayBefore(now time.Time, days int) pgtype.Date {
	y, m, d := now.In(jst).Date()
	return pgtype.Date{Time: time.Date(y, m, d-days, 0, 0, 0, 0, time.UTC), Valid: true}
}

// personal は、電話番号、郵便番号、メールアドレスのように見えるもの。検索欄に誤って貼り付けられることがある。
var personal = regexp.MustCompile(`@|[0-9]([-ー‐−. ()]*[0-9]){6}`)

// recordable は、探された言葉を、数えるときの形にする。残さないものは空を返す。
func recordable(query string) string {
	if utf8.RuneCountInString(query) > maxRecorded || personal.MatchString(fold(query)) {
		return ""
	}
	return strings.Join(termsOf(query), " ")
}

// RecordSearch は、お客さまが探した言葉を数える。
func (h *Handler) RecordSearch(ctx context.Context, req *connect.Request[searchv1.RecordSearchRequest]) (*connect.Response[searchv1.RecordSearchResponse], error) {
	if err := authn.RequireKind(ctx, authn.KindGuest, authn.KindMember); err != nil {
		return nil, err
	}
	res := connect.NewResponse(&searchv1.RecordSearchResponse{})
	query := recordable(req.Msg.GetQuery())
	if query == "" {
		return res, nil
	}
	var misses int64
	if err := pgx.BeginTxFunc(ctx, h.DB, wordTx, func(tx pgx.Tx) error {
		n, err := countProducts(ctx, store.New(tx), strings.Fields(query), 1)
		if n == 0 {
			misses = 1
		}
		return err
	}); err != nil {
		return nil, err
	}
	return res, store.New(h.DB).CountSearchedWord(ctx, store.CountSearchedWordParams{Day: dayBefore(time.Now(), 0), Query: query, Misses: misses, MaxWords: maxWordsPerDay})
}

// countProducts は、お客さまが terms で探したときに見つかる商品を、most まで数える。
func countProducts(ctx context.Context, q *store.Queries, terms []string, most int32) (int64, error) {
	terms, err := chooseTerms(ctx, q, terms, "")
	if err != nil {
		return 0, err
	}
	return countMatches(ctx, q, conditionFor(terms), "", most)
}

// WordHandler は WordService の実装。
type WordHandler struct{ DB *pgxpool.Pool }

// Run は、ctx が終わるまで、足された言い換えを読み直す。複数台で動かすと、ほかの台で足されることがある。
func (h *WordHandler) Run(ctx context.Context, interval time.Duration, log *slog.Logger) error {
	for {
		if err := h.Load(ctx); err != nil && ctx.Err() == nil {
			log.WarnContext(ctx, "言い換えを読み直せませんでした。後でやり直します", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

// requireEditor は、商品を見せる仕事をする運営だけを通す。
func requireEditor(ctx context.Context) error {
	return authn.RequireStaffRole(ctx, "product_reviewer", "admin")
}

func (h *WordHandler) ListSearchedWords(ctx context.Context, req *connect.Request[searchv1.ListSearchedWordsRequest]) (*connect.Response[searchv1.ListSearchedWordsResponse], error) {
	if err := requireEditor(ctx); err != nil {
		return nil, err
	}
	m := req.Msg
	days, size, skip := int(m.GetDays()), int(m.GetPageSize()), 0
	if days == 0 {
		days = defaultWordDays
	}
	if days < 0 || days > maxWordDays {
		return nil, invalid("days は1から90までです")
	}
	if size <= 0 {
		size = defaultWordPage
	}
	size = min(size, maxPageSize)
	if t := m.GetPageToken(); t != "" {
		n, err := strconv.ParseInt(t, 10, 32)
		if err != nil || n < 0 {
			return nil, invalid("page_token が正しくありません")
		}
		skip = int(n)
	}
	res := &searchv1.ListSearchedWordsResponse{}
	err := pgx.BeginTxFunc(ctx, h.DB, wordTx, func(tx pgx.Tx) error {
		q := store.New(tx)
		rows, err := q.ListSearchedWords(ctx, store.ListSearchedWordsParams{Since: dayBefore(time.Now(), days-1), MissedOnly: m.GetMissedOnly(), MaxRows: int32(size + 1), Skip: int32(skip)})
		if err != nil {
			return err
		}
		if len(rows) > size {
			rows, res.NextPageToken = rows[:size], strconv.Itoa(skip+size)
		}
		for _, r := range rows {
			w := &searchv1.SearchedWord{Query: r.Query, Searches: r.Searches, Misses: r.Misses, LastSearchedOn: r.LastDay.Time.Format(time.DateOnly)}
			terms := strings.Fields(r.Query)
			if w.ProductsNow, err = countProducts(ctx, q, terms, maxProductsNow); err != nil {
				return err
			}
			if w.ProductsNow == 0 {
				for _, t := range terms {
					if n, err := countProducts(ctx, q, []string{t}, 1); err != nil {
						return err
					} else if n == 0 {
						w.MissingTerms = append(w.MissingTerms, t)
					}
				}
			}
			res.Words = append(res.Words, w)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}
