package search

import "strings"

// 子音ごとの、a i u e o の順のかな。ないものは空白。ヘボン式と訓令式の両方を読む。
var romaji = func() map[string]string {
	res := map[string]string{"n'": "ん", "nn": "ん", "fu": "ふ"}
	for _, row := range strings.Split(`
 |あ い う え お
k|か き く け こ
s|さ し す せ そ
t|た ち つ て と
n|な に ぬ ね の
h|は ひ ふ へ ほ
m|ま み む め も
y|や - ゆ - よ
r|ら り る れ ろ
w|わ - - - を
g|が ぎ ぐ げ ご
z|ざ じ ず ぜ ぞ
d|だ ぢ づ で ど
b|ば び ぶ べ ぼ
p|ぱ ぴ ぷ ぺ ぽ
ky|きゃ - きゅ - きょ
gy|ぎゃ - ぎゅ - ぎょ
sy|しゃ - しゅ - しょ
sh|しゃ し しゅ しぇ しょ
zy|じゃ - じゅ - じょ
j|じゃ じ じゅ じぇ じょ
ty|ちゃ - ちゅ - ちょ
ch|ちゃ ち ちゅ ちぇ ちょ
ts|- - つ - -
ny|にゃ - にゅ - にょ
hy|ひゃ - ひゅ - ひょ
by|びゃ - びゅ - びょ
py|ぴゃ - ぴゅ - ぴょ
my|みゃ - みゅ - みょ
ry|りゃ - りゅ - りょ
f|ふぁ ふぃ ふ ふぇ ふぉ`, "\n") {
		consonant, kana, _ := strings.Cut(row, "|")
		for i, k := range strings.Fields(kana) {
			if k != "-" {
				res[strings.TrimSpace(consonant)+"aiueo"[i:i+1]] = k
			}
		}
	}
	return res
}()

// kanaOf は、「tenugui」のようなローマ字をひらがなにする。ローマ字として読めない部分があれば false を返す。
func kanaOf(word string) (string, bool) {
	if len(word) < 3 {
		return "", false
	}
	var res strings.Builder
next:
	for i := 0; i < len(word); {
		for n := min(3, len(word)-i); n > 0; n-- {
			if k, ok := romaji[word[i:i+n]]; ok {
				// 「konnyaku」の nn は、後ろに母音か y があれば「ん」と「な行」に分ける。
				if word[i:i+n] == "nn" && i+2 < len(word) && strings.ContainsRune("aiueoy", rune(word[i+2])) {
					n = 1
				}
				res.WriteString(k)
				i += n
				continue next
			}
		}
		last := i+1 == len(word)
		switch c := word[i]; {
		case c == 'n' && (last || !strings.ContainsRune("aiueoy", rune(word[i+1]))):
			res.WriteString("ん")
		case !last && word[i+1] == c && strings.ContainsRune("kstcpgdbzjf", rune(c)), c == 't' && !last && word[i+1] == 'c':
			res.WriteString("っ")
		default:
			return "", false
		}
		i++
	}
	return res.String(), true
}
