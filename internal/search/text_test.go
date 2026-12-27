package search

import (
	"slices"
	"testing"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

func TestTermsOf(t *testing.T) {
	for in, want := range map[string][]string{
		"":              {},
		"　ｶｯﾌﾟ　カップ かっぷ": {"かっぷ"},
		"Ｔシャツ BLUE":     {"blue", "tしゃつ"},
		"ヴィンテージ":        {"ゔぃんてーじ"},
	} {
		if got := termsOf(in); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestGramsOf(t *testing.T) {
	if got := gramsOf("茶碗 茶", "ab"); !slices.Equal(got, []string{"a", "ab", "b", "碗", "茶", "茶碗"}) {
		t.Errorf("got %q", got)
	}
}

func TestTree(t *testing.T) {
	c := newTree([]store.Category{{ID: "1", Name: "食器"}, {ID: "2", ParentID: "1"}, {ID: "3", ParentID: "2"}, {ID: "4"}, {ID: "5", ParentID: "6"}, {ID: "6", ParentID: "5"}})
	got := c.under("1")
	slices.Sort(got)
	if !slices.Equal(got, []string{"1", "2", "3"}) || len(c.path("3")) != 3 || len(c.path("5")) > 6 || len(c.path("none")) != 0 {
		t.Errorf("got %v", got)
	}
}
