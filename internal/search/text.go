// Package search は、商品を探すための写しを作り、探した結果を返す。
package search

import (
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const (
	maxTerms = 8
	// textVersion は、文と tokens の作り方の番号。作り方を変えたら増やす。古い番号の商品は、起動した後に作り直す。
	textVersion = 2
)

// fold は、全角と半角、大文字と小文字の違いをなくす。
func fold(s string) string { return strings.ToLower(norm.NFKC.String(s)) }

// hiragana は、カタカナをひらがなにする。
func hiragana(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'ァ' && r <= 'ヶ' {
			return r - 'ァ' + 'ぁ'
		}
		return r
	}, s)
}

// normalize は、全角と半角、大文字と小文字、カタカナとひらがなの違いをなくす。
func normalize(s string) string { return strings.Join(strings.Fields(hiragana(fold(s))), " ") }

// termsOf は、入力を空白で区切った言葉にする。読みを調べられるように、カタカナは残す。
func termsOf(query string) []string {
	return compactTerms(strings.Fields(fold(query)))
}

// compactTerms は、同じ言葉を1つにまとめる。入れた順は変えない。
func compactTerms(terms []string) []string {
	res := []string{}
	for _, t := range terms {
		if len(res) < maxTerms && !slices.ContainsFunc(res, func(r string) bool { return hiragana(r) == hiragana(t) }) {
			res = append(res, t)
		}
	}
	return res
}

// gramsOf は、含まれる1文字と2文字の組を返す。日本語は単語の区切りがないので、この組を索引にする。
func gramsOf(texts ...string) []string {
	res := []string{}
	for _, t := range texts {
		for _, word := range strings.Fields(t) {
			r := []rune(word)
			for i := range r {
				res = append(res, string(r[i]))
				if i+1 < len(r) {
					res = append(res, string(r[i:i+2]))
				}
			}
		}
	}
	slices.Sort(res)
	return slices.Compact(res)
}

// 索引に入れる印。文字の組には空白が入らないので、混ざらない。
const (
	inLabel = "s " // 商品名、種類、店舗、カテゴリのどれかの名前にある
	inName  = "n " // 商品名にある
)

// document は、1つの商品の、探す対象になる文。
type document struct {
	name        string
	labels      []string // 種類、選択肢、店舗、カテゴリの名前
	description string
}

func (d document) full() string {
	names := append([]string{d.name}, d.labels...)
	all := append(slices.Clone(names), d.description)
	for _, s := range names {
		// 「うつわ まるよし」を、空白を入れずに探しても見つかるようにする。
		if words := strings.Fields(s); len(words) > 1 {
			all = append(all, strings.Join(words, ""))
		}
	}
	return normalize(strings.Join(all, " "))
}

// nameTokens は、名前だけから作る印を返す。読みも名前だけから作る。説明まで含めると、同じ読みの関係ない言葉が増える。
func (d document) nameTokens() []string {
	res := []string{}
	add := func(where string, keys []string) {
		for _, k := range keys {
			res = append(res, where+k)
		}
	}
	add(inName, gramsOf(normalize(d.name)))
	add(inName, readingKeys(d.name))
	for _, s := range append([]string{d.name}, d.labels...) {
		add(inLabel, readingKeys(s))
		for _, r := range normalize(s) {
			if r != ' ' {
				res = append(res, inLabel+string(r))
			}
		}
	}
	slices.Sort(res)
	return slices.Compact(res)
}

// condition は、入れた言葉を、問い合わせに渡す形にしたもの。names、others、productNames は、terms と同じ順番に並び、なければ空。
type condition struct {
	query        string   // 索引を引く式。言葉がなければ空
	hasLongTerm  bool     // 索引だけでは決まらない、3文字以上の言葉があるか
	terms        []string // 入れた言葉そのもの
	names        []string // 名前にある、読みと言い換えの式
	others       []string // 説明も含めて探す、言い換えの式
	productNames []string // 商品名だけにある、読みと言い換えの式
}

func conditionOf(query string) condition { return conditionFor(termsOf(query)) }

func conditionFor(terms []string) condition {
	c := condition{terms: []string{}, names: []string{}, others: []string{}, productNames: []string{}}
	var all []string
	for _, word := range terms {
		term := hiragana(word)
		names, others, productNames := alternativesOf(word)
		c.hasLongTerm = c.hasLongTerm || len([]rune(term)) > 2
		c.terms = append(c.terms, term)
		c.names = append(c.names, strings.Join(names, " | "))
		c.others = append(c.others, strings.Join(others, " | "))
		c.productNames = append(c.productNames, strings.Join(productNames, " | "))
		all = append(all, "("+strings.Join(slices.Concat([]string{allOf("", gramsOf(term))}, names, others), " | ")+")")
	}
	c.query = strings.Join(all, " & ")
	return c
}

// alternativesOf は、word と同じものを指す、別の書き方と言い方を探す式を返す。
func alternativesOf(word string) (names, others, productNames []string) {
	for i, f := range formsOf(word) {
		for _, k := range matchKeys(f.text) {
			names = append(names, lexeme(inLabel+k))
			productNames = append(productNames, lexeme(inName+k))
		}
		text := normalize(f.text)
		n := len([]rune(text))
		switch {
		case i == 0 || f.readingOnly: // 入れた言葉そのものは、別に探す
		case n == 1 && hasKanji(text):
			// 1文字の言い換えは、説明の中の関係ない言葉にも当たるので、名前だけで探す。
			names = append(names, lexeme(inLabel+text))
			productNames = append(productNames, lexeme(inName+text))
		case n >= 3 || n == 2 && hasKanji(text):
			others = append(others, allOf("", gramsOf(text)))
			productNames = append(productNames, allOf(inName, gramsOf(text)))
		}
	}
	return names, others, productNames
}

// allOf は、where にすべての grams があることを表す式を返す。
func allOf(where string, grams []string) string {
	res := make([]string, len(grams))
	for i, g := range grams {
		res[i] = lexeme(where + g)
	}
	return "(" + strings.Join(res, " & ") + ")"
}

var escape = strings.NewReplacer(`'`, `''`, `\`, `\\`)

// lexeme は、s を tsquery の1つの印として書く。
func lexeme(s string) string { return "'" + escape.Replace(s) + "'" }
