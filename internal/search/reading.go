package search

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/ikawaha/kagome-dict/ipa"
	"github.com/ikawaha/kagome/v2/tokenizer"
)

// maxWords は、つなげて1つの言葉とみなす、区切りの数の上限。「どら」「焼き」のように分かれる言葉を探すために使う。
const maxWords = 5

//go:embed synonyms.txt
var synonymsFile string

type dictionary struct {
	*tokenizer.Tokenizer
	// synonyms は、揃えた言葉か、その読みから、言い換えを引く。
	synonyms map[string][]string
	// known は、言い換えの辞書に出てくる、すべての言葉。
	known map[string]bool
}

// Load は、辞書を読み込んでおく。1秒近くかかるので、最初の検索を待たせないように起動のときに呼ぶ。
func Load() { words() }

// words は、読みの辞書と言い換えの辞書を返す。
var words = sync.OnceValue(func() *dictionary {
	t, err := tokenizer.New(ipa.Dict(), tokenizer.OmitBosEos())
	if err != nil {
		panic(err) // 埋め込んだ辞書が壊れているときだけ起きる
	}
	d := &dictionary{Tokenizer: t, known: map[string]bool{}}
	if d.synonyms, err = d.parseSynonyms(synonymsFile); err != nil {
		panic(err) // synonyms.txt の書き方が違うときだけ起きる。テストで確かめている
	}
	for _, list := range d.synonyms {
		for _, w := range list {
			d.known[normalize(w)] = true
		}
	}
	return d
})

// parseSynonyms は、synonyms.txt を読む。書き方はファイルの先頭にある。
func (d *dictionary) parseSynonyms(file string) (map[string][]string, error) {
	res := map[string][]string{}
	for i, line := range strings.Split(file, "\n") {
		line, _, _ = strings.Cut(line, "#")
		if strings.TrimSpace(line) == "" {
			continue
		}
		left, right, narrow := strings.Cut(line, ">")
		same, narrower := strings.Fields(left), strings.Fields(right)
		if len(same) == 0 || strings.Contains(right, ">") || narrow && len(narrower) == 0 || !narrow && len(same) < 2 {
			return nil, fmt.Errorf("search: synonyms.txt の%d行目の書き方が正しくありません", i+1)
		}
		for _, w := range same {
			keys := []string{normalize(w), d.reading(fold(w))}
			for _, k := range slices.Compact(keys) {
				if k == "" {
					continue
				}
				for _, other := range slices.Concat(same, narrower) {
					if other != w {
						res[k] = append(res[k], other)
					}
				}
			}
		}
	}
	return res, nil
}

// form は、入れた言葉と同じものを指す、1つの言葉。
type form struct {
	text string
	// readingOnly は、文字の並びでは探さず、読みの合う言葉だけを探すことを表す。
	readingOnly bool
}

// formsOf は、word と、それと同じものを指す言葉を返す。先頭は word のまま。
func formsOf(word string) []form {
	res := []form{{text: word}}
	for _, p := range []string{"お", "ご", "御"} {
		if rest, ok := strings.CutPrefix(word, p); ok && rest != "" {
			// かなだけなら、「おちょこ」の「お」のように、外すと別の言葉になることがある。
			res = append(res, form{text: rest, readingOnly: !hasKanji(rest)})
		}
	}
	if kana, ok := kanaOf(word); ok {
		res = append(res, form{text: kana, readingOnly: true})
	}
	for _, f := range slices.Clone(res) {
		if f.readingOnly {
			continue
		}
		for _, s := range words().synonyms[normalize(f.text)] {
			if s = fold(s); !slices.ContainsFunc(res, func(f form) bool { return f.text == s }) {
				res = append(res, form{text: s})
			}
		}
	}
	return res
}

func isKana(r rune) bool { return r >= 'ぁ' && r <= 'ゖ' || r == 'ー' }

func allKana(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !isKana(r) })
}

func isKanji(r rune) bool { return unicode.Is(unicode.Han, r) }

func hasKanji(s string) bool { return strings.ContainsFunc(s, isKanji) }

// readingOf は、区切った1つの言葉の読みをひらがなで返す。分からなければ空。
func readingOf(t tokenizer.Token) string {
	if s := normalize(t.Surface); allKana(s) {
		return s
	}
	r, _ := t.Reading()
	if r = normalize(r); allKana(r) {
		return r
	}
	return ""
}

// reading は、s 全体の読みを返す。分からない部分があれば空。
func (d *dictionary) reading(s string) string {
	if h := hiragana(s); allKana(h) {
		return h
	}
	var res strings.Builder
	for _, t := range d.Analyze(s, tokenizer.Search) {
		r := readingOf(t)
		if r == "" {
			return ""
		}
		res.WriteString(r)
	}
	return res.String()
}

// 読みの印は、次の3つの形にする。1文字の読みは、同じ読みの言葉が多すぎるので使わない。
//
//	=はし    読みが「はし」の言葉がある
//	=はし/   かなだけの「はし」がある
//	=はし/箸 読みが「はし」で、箸の字を使う言葉がある
//
// かなで探すときは1つ目を、漢字を使って探すときは、残りの2つを引く。
// こうすると、「手拭い」で「手ぬぐい」が見つかり、「箸」で「橋」は見つからない。
func keysOf(reading, surface string) []string {
	key := "=" + reading
	res := []string{key + "/"}
	for _, r := range surface {
		if isKanji(r) {
			res = append(res, key+"/"+string(r))
		}
	}
	return res
}

func long(reading string) bool { return len([]rune(reading)) >= 2 }

// matchKeys は、word と同じ読みの言葉を探す印を返す。どれか1つがあれば、見つかったとする。
func matchKeys(word string) []string {
	r := words().reading(word)
	if !long(r) {
		return nil
	}
	if !hasKanji(word) {
		return []string{"=" + r}
	}
	return keysOf(r, word)
}

// readingKeys は、text に含まれる言葉の、読みの印を返す。
func readingKeys(text string) []string {
	tokens := words().Analyze(fold(text), tokenizer.Search)
	var res []string
	for i := range tokens {
		var reading, surface string
		for j := i; j < min(i+maxWords, len(tokens)); j++ {
			r := readingOf(tokens[j])
			if r == "" {
				break
			}
			reading, surface = reading+r, surface+tokens[j].Surface
			if !long(reading) || j == i && isParticle(tokens[j]) {
				continue
			}
			res = append(res, "="+reading)
			if hasKanji(surface) {
				res = append(res, keysOf(reading, surface)[1:]...)
			} else {
				res = append(res, "="+reading+"/")
			}
		}
	}
	return res
}

// isParticle は、「から」のような、それだけでは探さない言葉かを返す。
func isParticle(t tokenizer.Token) bool {
	pos := t.POS()
	return len(pos) > 0 && (pos[0] == "助詞" || pos[0] == "助動詞")
}
