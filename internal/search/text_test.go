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
		"Ｔシャツ BLUE":     {"tしゃつ", "blue"},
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

func TestSplitTerms(t *testing.T) {
	for in, want := range map[string][]string{
		"藍の皿":         {"藍", "皿"},
		"白い皿":         {"白", "皿"},
		"電子レンジで使える茶碗": {"電子レンジ", "茶碗"},
		"電子レンジ対応":     {"電子レンジ"},
		"名入れできる茶碗":    {"名入れ", "茶碗"},
		"割れない皿":       nil,
		"赤くて丸い皿 お茶碗":  {"赤", "丸", "皿", "お茶碗"},
		"茶碗":          nil,
		"どら焼き":        nil,
		"波もよう":        nil,
		"母の日":         nil, // 「母」と「日」では、関係のない商品が出る
		"子ども用":        nil, // 言い換えの辞書にある
		"てぬくい":        nil,
		"":            nil,
		"% の":         nil,
	} {
		if got := splitTerms(termsOf(in)); !slices.Equal(got, want) || (got == nil) != (want == nil) {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

func TestKanaOf(t *testing.T) {
	for in, want := range map[string]string{
		"tenugui": "てぬぐい", "chawan": "ちゃわん", "tyawan": "ちゃわん", "kitte": "きって", "matcha": "まっちゃ", "konnyaku": "こんにゃく", "senbei": "せんべい", "kinchaku": "きんちゃく",
		"sara": "さら", "hon'ya": "ほんや", "anna": "あんな",
		"blue": "", "table": "", "ab": "", "皿sara": "",
	} {
		if got, ok := kanaOf(in); got != want || ok != (want != "") {
			t.Errorf("%s: got %q %v, want %q", in, got, ok, want)
		}
	}
}

func TestVocabulary(t *testing.T) {
	got := vocabulary("p", []string{"輪つなぎの手ぬぐい", "しょうゆせんべい", "お祝い（紅白蝶結び）"})
	for word, reading := range map[string]string{"手ぬぐい": "てぬぐい", "輪つなぎ": "わつなぎ", "しょうゆせんべい": "しょうゆせんべい", "せんべい": "せんべい", "お祝い": "おいわい"} {
		if i := slices.Index(got.Words, word); i < 0 || got.Readings[i] != reading {
			t.Errorf("%s がありません: %q %q", word, got.Words, got.Readings)
		}
	}
}

func TestCorrect(t *testing.T) {
	var list []store.ListWordsRow
	for i, w := range []string{"手ぬぐい", "どら焼き", "金平糖", "せんべい", "茶碗", "ふろしき", "丸皿", "皿", "橋", "ふろしき包み"} {
		list = append(list, store.ListWordsRow{Word: w, Reading: words().reading(w), Products: int64(10 - i)})
	}
	for in, want := range map[string]string{
		"てぬくい": "手ぬぐい", "てぬぐ": "手ぬぐい", "ドラヤギ": "どら焼き", "どら燒き": "どら焼き", "こんぺいとお": "金平糖", "せんべえ": "せんべい", "てぐぬい": "手ぬぐい",
		"ちゃわ": "茶碗", "ふろしk": "ふろしき", "tenuguyi": "", "tenukui": "手ぬぐい", "白皿": "", "箸": "", "パソコン": "", "abc": "", "%": "",
	} {
		if got := correct(in, list); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

func TestTypingOf(t *testing.T) {
	for in, want := range map[string]string{
		"てぬg": "てぬ", "テヌ": "てぬ", "tenu": "てぬ", "tenug": "てぬ", "ten": "て", "senb": "せ", "te": "て", "t": "", "茶碗": "ちゃわん", "名": "", "blue": "", "%": "",
	} {
		if got := typingOf(in).reading; got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}
