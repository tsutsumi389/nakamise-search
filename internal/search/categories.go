package search

import (
	"slices"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

// tree は、親をたどれるカテゴリの一覧。
type tree map[string]store.Category

func newTree(rows []store.Category) tree {
	t := tree{}
	for _, c := range rows {
		t[c.ID] = c
	}
	return t
}

// path は、id から最上位までのカテゴリを返す。親が輪になっていても止まる。
func (t tree) path(id string) []store.Category {
	var res []store.Category
	for c, ok := t[id]; ok && len(res) < len(t); c, ok = t[c.ParentID] {
		res = append(res, c)
	}
	return res
}

// under は、id と、その下にあるすべてのカテゴリのIDを返す。
func (t tree) under(id string) []string {
	res := []string{id}
	for child := range t {
		if child != id && slices.ContainsFunc(t.path(child), func(c store.Category) bool { return c.ID == id }) {
			res = append(res, child)
		}
	}
	return res
}
