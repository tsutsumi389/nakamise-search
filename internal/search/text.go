// Package search は、商品を探すための写しを作り、探した結果を返す。
package search

import (
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const maxTerms = 8

// normalize は、全角と半角、大文字と小文字、カタカナとひらがなの違いをなくす。
func normalize(s string) string {
	s = strings.ToLower(norm.NFKC.String(s))
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r >= 'ァ' && r <= 'ヶ' {
			return r - 'ァ' + 'ぁ'
		}
		return r
	}, s)), " ")
}

// termsOf は、入力を空白で区切った言葉にする。
func termsOf(query string) []string {
	terms := strings.Fields(normalize(query))
	slices.Sort(terms)
	terms = slices.Compact(terms)
	return terms[:min(len(terms), maxTerms)]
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
