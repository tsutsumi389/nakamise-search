package search

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
	"uuid"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	searchv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1"
	"github.com/tsutsumi389/nakamise-service-kit/audit"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

const (
	maxSynonyms     = 500
	maxSynonymWords = 20
	maxSynonymWord  = 30
)

// Load は、足された言い換えを読み、検索に使う。
func (h *WordHandler) Load(ctx context.Context) error {
	rows, err := store.New(h.DB).ListSynonyms(ctx)
	if err != nil {
		return err
	}
	groups := make([]group, len(rows))
	for i, r := range rows {
		groups[i] = group{r.Words, r.Narrower}
	}
	words().setAdded(groups)
	return nil
}

func (h *WordHandler) ListSynonyms(ctx context.Context, _ *connect.Request[searchv1.ListSynonymsRequest]) (*connect.Response[searchv1.ListSynonymsResponse], error) {
	if err := requireEditor(ctx); err != nil {
		return nil, err
	}
	rows, err := store.New(h.DB).ListSynonyms(ctx)
	if err != nil {
		return nil, err
	}
	res := &searchv1.ListSynonymsResponse{}
	for _, r := range rows {
		res.Synonyms = append(res.Synonyms, synonymProto(r))
	}
	for _, g := range words().groups {
		res.Synonyms = append(res.Synonyms, &searchv1.Synonym{Content: &searchv1.SynonymContent{Words: g.same, Narrower: g.narrower}, BuiltIn: true})
	}
	return connect.NewResponse(res), nil
}

func (h *WordHandler) CreateSynonym(ctx context.Context, req *connect.Request[searchv1.CreateSynonymRequest]) (*connect.Response[searchv1.CreateSynonymResponse], error) {
	g, err := groupOf(req.Msg.GetContent())
	res, err := h.change(ctx, "synonym.create", err, func(q *store.Queries) (store.Synonym, error) {
		if err := q.LockSynonyms(ctx); err != nil {
			return store.Synonym{}, err
		}
		if n, err := q.CountSynonyms(ctx); err != nil {
			return store.Synonym{}, err
		} else if n >= maxSynonyms {
			return store.Synonym{}, connect.NewError(connect.CodeFailedPrecondition, errors.New("言い換えは"+strconv.Itoa(maxSynonyms)+"件までです。使わないものを消してください"))
		}
		return q.AddSynonym(ctx, store.AddSynonymParams{ID: uuid.NewV7().String(), Words: g.same, Narrower: g.narrower})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&searchv1.CreateSynonymResponse{Synonym: res}), nil
}

func (h *WordHandler) UpdateSynonym(ctx context.Context, req *connect.Request[searchv1.UpdateSynonymRequest]) (*connect.Response[searchv1.UpdateSynonymResponse], error) {
	g, err := groupOf(req.Msg.GetContent())
	res, err := h.change(ctx, "synonym.update", err, func(q *store.Queries) (store.Synonym, error) {
		if _, err := uuid.Parse(req.Msg.GetId()); err != nil {
			return store.Synonym{}, pgx.ErrNoRows
		}
		return q.UpdateSynonym(ctx, store.UpdateSynonymParams{ID: req.Msg.GetId(), Words: g.same, Narrower: g.narrower})
	})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&searchv1.UpdateSynonymResponse{Synonym: res}), nil
}

func (h *WordHandler) DeleteSynonym(ctx context.Context, req *connect.Request[searchv1.DeleteSynonymRequest]) (*connect.Response[searchv1.DeleteSynonymResponse], error) {
	if _, err := h.change(ctx, "synonym.delete", nil, func(q *store.Queries) (store.Synonym, error) {
		if _, err := uuid.Parse(req.Msg.GetId()); err != nil {
			return store.Synonym{}, pgx.ErrNoRows
		}
		return q.DeleteSynonym(ctx, req.Msg.GetId())
	}); err != nil {
		return nil, err
	}
	return connect.NewResponse(&searchv1.DeleteSynonymResponse{}), nil
}

// change は、権限、入力（wrong）の順に確かめてから fn を行い、操作の記録を残して、検索にすぐ反映する。
func (h *WordHandler) change(ctx context.Context, action string, wrong error, fn func(*store.Queries) (store.Synonym, error)) (*searchv1.Synonym, error) {
	if err := requireEditor(ctx); err != nil {
		return nil, err
	}
	if wrong != nil {
		return nil, wrong
	}
	var row store.Synonym
	if err := postgres.InTx(ctx, h.DB, func(tx pgx.Tx) (err error) {
		if row, err = fn(store.New(tx)); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{Action: action, Target: row.ID, Detail: map[string]any{"words": row.Words, "narrower": row.Narrower}})
	}); errors.Is(err, pgx.ErrNoRows) {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("言い換えが見つかりません"))
	} else if err != nil {
		return nil, err
	}
	// 保存は済んでいるので、ここで失敗しても成功を返す。次に読み直すときに反映する。
	_ = h.Load(ctx)
	return synonymProto(row), nil
}

// groupOf は、入力を確かめて、保存する形にする。
func groupOf(c *searchv1.SynonymContent) (group, error) {
	g := group{trimmed(c.GetWords()), trimmed(c.GetNarrower())}
	switch all := slices.Concat(g.same, g.narrower); {
	case len(g.same) == 0, len(g.same) == 1 && len(g.narrower) == 0:
		return g, invalid("同じものを指す言葉を2つ以上入れるか、含まれる言葉を1つ以上入れてください")
	case len(g.same) > maxSynonymWords, len(g.narrower) > maxSynonymWords:
		return g, invalid("言葉は" + strconv.Itoa(maxSynonymWords) + "個までです")
	case slices.ContainsFunc(all, func(w string) bool { return w == "" || utf8.RuneCountInString(w) > maxSynonymWord }):
		return g, invalid("1つの言葉は1から" + strconv.Itoa(maxSynonymWord) + "文字です")
	case slices.ContainsFunc(all, func(w string) bool { return len(strings.Fields(w)) > 1 }):
		return g, invalid("言葉の中に空白は入れられません")
	case hasDuplicate(all):
		return g, invalid("同じ言葉が重なっています。カタカナとひらがなの違いは自動で合わせるので、どちらか1つにしてください")
	}
	return g, nil
}

// hasDuplicate は、揃えると同じになる言葉があるかを返す。
func hasDuplicate(words []string) bool {
	seen := make([]string, len(words))
	for i, w := range words {
		seen[i] = normalize(w)
	}
	slices.Sort(seen)
	return len(slices.Compact(seen)) < len(words)
}

func trimmed(words []string) []string {
	res := make([]string, len(words))
	for i, w := range words {
		res[i] = strings.TrimSpace(w)
	}
	return res
}

func synonymProto(r store.Synonym) *searchv1.Synonym {
	return &searchv1.Synonym{Id: r.ID, Content: &searchv1.SynonymContent{Words: r.Words, Narrower: r.Narrower}, UpdatedAt: timestamppb.New(r.UpdatedAt)}
}
