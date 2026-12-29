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
		if got := conditionOf(in).terms; !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestGramsOf(t *testing.T) {
	if got := gramsOf("茶碗 茶", "ab"); !slices.Equal(got, []string{"a", "ab", "b", "碗", "茶", "茶碗"}) {
		t.Errorf("got %q", got)
	}
}

func TestReadingKeys(t *testing.T) {
	for text, want := range map[string]string{
		"波もようの茶碗":   "=ちゃわん/碗",
		"つぶあんのどら焼き": "=どらやき",  // 「どら」と「焼き」に分かれる
		"ちゃわん":      "=ちゃわん/", // 「ちゃわ」と「ん」に分かれる
		"青緑のフロシキ":   "=ふろしき/",
		"日本の橋とカフェ箸": "=はし/橋",
	} {
		if got := readingKeys(text); !slices.Contains(got, want) {
			t.Errorf("%s: got %q, want %q", text, got, want)
		}
	}
	if got := readingKeys("町から絵"); slices.Contains(got, "=から") || slices.Contains(got, "=え") {
		t.Errorf("got %q", got)
	}
}

func TestSynonyms(t *testing.T) {
	d := words()
	for _, bad := range []string{"皿", "皿 >", "> 皿", "菓子 > 飴 > 餅"} {
		if _, err := d.parseSynonyms(bad); err == nil {
			t.Errorf("%q: 誤りになりません", bad)
		}
	}
	for word, want := range map[string]string{"プレート": "皿", "お菓子": "スイーツ", "わがし": "どら焼き", "お茶碗": "茶碗"} {
		if got := formsOf(word); got[0].text != word || !slices.Contains(got, form{text: want}) {
			t.Errorf("%s: got %v, want %q", word, got, want)
		}
	}
	for word, bad := range map[string]string{"どら焼き": "和菓子", "おちょこ": "チョコレート"} {
		if got := formsOf(word); slices.Contains(got, form{text: bad}) {
			t.Errorf("%s: got %v", word, got)
		}
	}
}

func TestLexeme(t *testing.T) {
	if got := lexeme(`a'b\c`); got != `'a''b\\c'` {
		t.Errorf("got %s", got)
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
