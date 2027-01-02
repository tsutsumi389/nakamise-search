package search

import (
	"regexp"
	"slices"

	searchv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1"
)

// giftServiceNames は、贈り物のためのことを、DBに保存する名前にする。
var giftServiceNames = map[searchv1.GiftService]string{
	searchv1.GiftService_GIFT_SERVICE_ENGRAVING: "engraving",
	searchv1.GiftService_GIFT_SERVICE_NOSHI:     "noshi",
}

// 選択肢の名前は店舗が自由に決めるので、よくある書き方から見分ける。揃えた文に当てるので、カタカナはひらがなで書く。
var (
	engravingName = regexp.MustCompile(`名入れ|名いれ|名前入れ|名前を入れ|ねーむ入れ`)
	noshiName     = regexp.MustCompile(`(^|[^た])のし|熨斗`) // 「たのしい」は除く
	declineName   = regexp.MustCompile(`なし|無し|不要|しない|付けない|つけない`)
)

// giftServices は、選択肢と、選ぶものの名前から、できることを返す。「のしなし」のような、断るためのものは数えない。
func giftServices(optionNames []string) []string {
	res := []string{}
	for _, name := range optionNames {
		name = normalize(name)
		if declineName.MatchString(name) {
			continue
		}
		if engravingName.MatchString(name) {
			res = append(res, giftServiceNames[searchv1.GiftService_GIFT_SERVICE_ENGRAVING])
		}
		if noshiName.MatchString(name) {
			res = append(res, giftServiceNames[searchv1.GiftService_GIFT_SERVICE_NOSHI])
		}
	}
	slices.Sort(res)
	return slices.Compact(res)
}

func giftNames(services []searchv1.GiftService) ([]string, error) {
	res := []string{}
	for _, s := range services {
		name, ok := giftServiceNames[s]
		if !ok {
			return nil, invalid("gift_services が正しくありません")
		}
		res = append(res, name)
	}
	return res, nil
}
