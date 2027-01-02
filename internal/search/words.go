package search

import (
	"slices"
	"strings"

	"github.com/ikawaha/kagome/v2/tokenizer"

	"github.com/tsutsumi389/nakamise-search/internal/store"
)

// 言葉の切れ目になる助詞。「波もよう」の「も」のように、言葉の一部にもなるものは入れない。
var breaks = []string{"の", "で", "に", "を", "が", "は", "と", "へ", "や", "から", "まで"}

// 商品を表さないので、分けて探すときに外す言葉。
var fillers = []string{"使える", "使う", "できる", "出来る", "する", "ある", "なる", "対応", "用", "向け", "可", "可能", "いい", "良い", "よい"}

// chunk は、文の中の、ひとまとまりの言葉。「の」や「で」で区切る。
type chunk struct {
	text   string
	tokens []tokenizer.Token
}

func chunksOf(text string) []chunk {
	var res []chunk
	var now chunk
	end := func() {
		if now.text != "" {
			res = append(res, now)
		}
		now = chunk{}
	}
	afterAdjective := false
	for i, t := range words().Analyze(fold(text), tokenizer.Normal) {
		pos, base := t.POS(), t.Surface
		if b, ok := t.BaseForm(); ok {
			base = b
		}
		kind := ""
		if len(pos) > 0 {
			kind = pos[0]
		}
		switch {
		case !strings.ContainsFunc(t.Surface, isWordRune):
			end()
		case slices.Contains(fillers, base), kind == "助詞" && i > 0 && slices.Contains(breaks, t.Surface), kind == "助動詞" && base == "だ":
			end()
		case kind == "形容詞" && now.text != "" && !hasKanji(t.Surface):
			// 「てぬくい」の「ぬくい」のように、知らない言葉の一部が形容詞に見えることがある。
			now.text += t.Surface
			now.tokens = append(now.tokens, t)
			end()
		case kind == "形容詞":
			end()
			// 「白い皿」で、種類が「白」の皿も見つかるようにする。
			if stem := strings.TrimSuffix(base, "い"); hasKanji(stem) {
				res = append(res, chunk{text: stem, tokens: []tokenizer.Token{t}})
			} else {
				res = append(res, chunk{text: t.Surface, tokens: []tokenizer.Token{t}})
			}
		case kind == "助詞" && now.text == "" && afterAdjective: // 「赤くて」の「て」
		default:
			now.text += t.Surface
			now.tokens = append(now.tokens, t)
		}
		afterAdjective = kind == "形容詞"
	}
	end()
	return res
}

func isWordRune(r rune) bool {
	return isKana(r) || isKanji(r) || r >= 'ァ' && r <= 'ヶ' || r == '々' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9'
}

// splitTerms は、続けて書いた言葉を、意味のまとまりに分ける。分けるものがなければ nil を返す。
func splitTerms(terms []string) []string {
	res := []string{}
	changed := false
	for _, t := range terms {
		parts := partsOf(t)
		changed = changed || parts != nil
		if parts == nil {
			parts = []string{t}
		}
		res = append(res, parts...)
	}
	if !changed {
		return nil
	}
	return compactTerms(res)
}

// partsOf は、「藍の皿」を「藍」と「皿」に分ける。分けられないか、分けると関係のない商品が出るものは nil を返す。
func partsOf(term string) []string {
	if len(words().synonymsOf(normalize(term))) > 0 {
		return nil // 辞書にある言葉は、そのままで意味が決まっている
	}
	var res []string
	clear := false
	for _, c := range chunksOf(term) {
		if len([]rune(c.text)) == 1 && !hasKanji(c.text) {
			return nil
		}
		clear = clear || isClear(c.text)
		res = append(res, c.text)
	}
	// 「母の日」を「母」と「日」に分けると、説明にその字があるだけの商品が出る。
	if !clear || len(res) == 1 && res[0] == term {
		return nil
	}
	return res
}

// isClear は、それだけで探しても、関係のない商品が出にくい言葉かを返す。1文字の言葉は、辞書にあるものだけを認める。
func isClear(word string) bool { return len([]rune(word)) > 1 || words().knows(normalize(word)) }

// vocabulary は、names に出てくる言葉と、その読みを返す。
func vocabulary(productID string, names []string) store.AddWordsParams {
	res := store.AddWordsParams{ProductID: productID, Words: []string{}, Readings: []string{}}
	add := func(word string) {
		if r := words().reading(word); long(r) && !slices.Contains(res.Words, word) {
			res.Words, res.Readings = append(res.Words, word), append(res.Readings, r)
		}
	}
	for _, name := range names {
		for _, c := range chunksOf(name) {
			add(c.text)
			for _, t := range c.tokens {
				if pos := t.POS(); len(pos) > 1 && pos[0] == "名詞" && slices.Contains([]string{"一般", "固有名詞", "サ変接続"}, pos[1]) && len([]rune(t.Surface)) > 1 {
					add(t.Surface)
				}
			}
		}
	}
	return res
}

// correct は、打ち間違えた term に、いちばん近い言葉を list から返す。近いものがなければ空。
func correct(term string, list []store.ListWordsRow) string {
	reading := words().reading(term)
	if kana, ok := kanaOf(term); ok {
		reading = kana
	}
	// 「ふろしk」のように、かな漢字変換の途中で送ったもの。
	typing := strings.TrimRight(hiragana(term), "abcdefghijklmnopqrstuvwxyz")
	if typing == hiragana(term) || !allKana(typing) || !long(typing) {
		typing = ""
	}
	best, bestCost, bestProducts := "", 99, int64(0)
	for _, w := range list {
		cost := 99
		if n := len([]rune(reading)); n >= 3 {
			if c := distance(reading, w.Reading); c <= allowed(max(n, len([]rune(w.Reading)))) {
				cost = c
			} else if strings.HasPrefix(w.Reading, reading) {
				cost = 5
			}
		}
		if typing != "" && strings.HasPrefix(w.Reading, typing) {
			cost = min(cost, 5)
		}
		// 読みの分からない漢字が混ざっているときは、文字のまま比べる。短い言葉は、1文字違うと別のものになる。
		if reading == "" && typing == "" {
			a, b := normalize(term), normalize(w.Word)
			if n := min(len([]rune(a)), len([]rune(b))); n >= 4 {
				if c := distance(a, b); c <= 2 {
					cost = c
				}
			}
		}
		if cost < bestCost || cost == bestCost && cost < 99 && (w.Products > bestProducts || w.Products == bestProducts && len(w.Word) < len(best)) {
			best, bestCost, bestProducts = w.Word, cost, w.Products
		}
	}
	return best
}

// allowed は、n 文字の言葉で、打ち間違いとみなす distance の上限。
func allowed(n int) int {
	switch {
	case n <= 3:
		return 1
	case n <= 6:
		return 2
	default:
		return 4
	}
}

// distance は、a を b にするのに直す文字の数の2倍を返す。隣との入れ替えは1文字、濁点、小さい字、長音の違いは半分と数える。
func distance(a, b string) int {
	x, y := []rune(a), []rune(b)
	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = 2 * i
	}
	for j := range y {
		d[0][j+1] = 2 * (j + 1)
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			d[i][j] = min(d[i-1][j]+2, d[i][j-1]+2, d[i-1][j-1]+replaceCost(x[i-1], y[j-1]))
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+2)
			}
		}
	}
	return d[len(x)][len(y)]
}

func replaceCost(a, b rune) int {
	switch {
	case a == b:
		return 0
	case plain(a) == plain(b) || a == 'ー' && strings.ContainsRune("あいうえお", b) || b == 'ー' && strings.ContainsRune("あいうえお", a):
		return 1
	default:
		return 2
	}
}

// plain は、濁点、半濁点、小さい字の違いをなくす。
func plain(r rune) rune {
	const from = "がぎぐげござじずぜぞだぢづでどばびぶべぼぱぴぷぺぽぁぃぅぇぉっゃゅょゎゔ"
	const to = "かきくけこさしすせそたちつてとはひふへほはひふへほあいうえおつやゆよわう"
	if i := strings.IndexRune(from, r); i >= 0 {
		return []rune(to)[i/3] // ひらがなは3バイト
	}
	return r
}
