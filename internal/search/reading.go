package search

import (
	_ "embed"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	// builtIn は synonyms.txt の言い換え。groups は、その中身を書いた順に並べたもの。
	builtIn synonymSet
	groups  []group
	// added は、運営が足した言い換え。サービスを動かしたまま入れ替える。
	added atomic.Pointer[synonymSet]
}

// group は、言い換えの1つの組。same のどれで探しても、same と narrower の商品が見つかる。
type group struct{ same, narrower []string }

// synonymSet は、言い換えを引くための表。
type synonymSet struct {
	// others は、揃えた言葉か、その読みから、言い換えを引く。
	others map[string][]string
	// known は、出てくるすべての言葉。
	known map[string]bool
}

// synonymsOf は、揃えた言葉 word の言い換えを返す。
func (d *dictionary) synonymsOf(word string) []string {
	return slices.Concat(d.builtIn.others[word], d.added.Load().others[word])
}

// knows は、揃えた言葉 word が、言い換えに出てくるかを返す。
func (d *dictionary) knows(word string) bool {
	return d.builtIn.known[word] || d.added.Load().known[word]
}

// setAdded は、運営が足した言い換えを groups に入れ替える。
func (d *dictionary) setAdded(groups []group) {
	set := d.synonymSet(groups)
	d.added.Store(&set)
}

// Load は、辞書を読み込んでおく。1秒近くかかるので、最初の検索を待たせないように起動のときに呼ぶ。
func Load() { words() }

// words は、読みの辞書と言い換えの辞書を返す。
var words = sync.OnceValue(func() *dictionary {
	t, err := tokenizer.New(ipa.Dict(), tokenizer.OmitBosEos())
	if err != nil {
		panic(err) // 埋め込んだ辞書が壊れているときだけ起きる
	}
	d := &dictionary{Tokenizer: t}
	if d.groups, err = parseSynonyms(synonymsFile); err != nil {
		panic(err) // synonyms.txt の書き方が違うときだけ起きる。テストで確かめている
	}
	d.builtIn = d.synonymSet(d.groups)
	d.setAdded(nil)
	return d
})

// parseSynonyms は、synonyms.txt を読む。書き方はファイルの先頭にある。
func parseSynonyms(file string) ([]group, error) {
	var res []group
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
		res = append(res, group{same, narrower})
	}
	return res, nil
}

func (d *dictionary) synonymSet(groups []group) synonymSet {
	res := synonymSet{map[string][]string{}, map[string]bool{}}
	for _, g := range groups {
		all := slices.Concat(g.same, g.narrower)
		for _, w := range all {
			res.known[normalize(w)] = true
		}
		for _, w := range g.same {
			for _, k := range slices.Compact([]string{normalize(w), d.reading(fold(w))}) {
				if k == "" {
					continue
				}
				for _, other := range all {
					if other != w {
						res.others[k] = append(res.others[k], other)
					}
				}
			}
		}
	}
	return res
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
		for _, s := range words().synonymsOf(normalize(f.text)) {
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
