package main

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	catalogv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/catalog/v1"
	inventoryv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/inventory/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	searchv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/search/v1/searchv1connect"
	sellerv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/seller/v1"
	supportv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/support/v1"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/event"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"
	"google.golang.org/protobuf/proto"

	"github.com/tsutsumi389/nakamise-search/db"
	"github.com/tsutsumi389/nakamise-search/internal/search"
)

const (
	tableware = "00000000-0000-7000-8000-000000000001"
	cups      = "00000000-0000-7000-8000-000000000002" // 食器の下
	sweets    = "00000000-0000-7000-8000-000000000003"
)

type env struct {
	*testing.T
	app     *app.App
	c       searchv1connect.SearchServiceClient
	url     string
	sent    int
	catalog *catalog
}

// catalog は、商品のサービスの代わり。
type catalog struct{ products sync.Map }

func (*catalog) ListCategories(context.Context, *connect.Request[catalogv1.ListCategoriesRequest]) (*connect.Response[catalogv1.ListCategoriesResponse], error) {
	return connect.NewResponse(&catalogv1.ListCategoriesResponse{Categories: []*catalogv1.Category{{Id: tableware, Name: "食器"}, {Id: cups, Name: "湯のみ", ParentId: tableware}, {Id: sweets, Name: "和菓子"}}}), nil
}

func (c *catalog) GetPublicProduct(_ context.Context, req *connect.Request[catalogv1.GetPublicProductRequest]) (*connect.Response[catalogv1.GetPublicProductResponse], error) {
	p, ok := c.products.Load(req.Msg.GetProductId())
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, errors.New("ありません"))
	}
	return connect.NewResponse(&catalogv1.GetPublicProductResponse{Product: p.(*catalogv1.PublicProduct)}), nil
}

func start(t *testing.T) *env {
	e := &env{T: t, catalog: &catalog{}}
	var url string
	e.app, url = testkit.Serve(t, db.Migrations(), func(a *app.App) error {
		return setup(a, 50*time.Millisecond, e.catalog)
	})
	e.url = url
	e.c = searchv1connect.NewSearchServiceClient(http.DefaultClient, url, testkit.As(authn.Principal{Subject: "g", Kind: authn.KindGuest}))
	return e
}

func (e *env) publish(shop string, m proto.Message) {
	e.Helper()
	e.sent++
	if err := postgres.InTx(e.Context(), e.app.DB, func(tx pgx.Tx) error {
		return event.NewOutbox("other").Add(e.Context(), tx, shop, time.Now(), m)
	}); err != nil {
		e.Fatal(err)
	}
}

// settle は、届けたイベントがすべて処理されるのを待つ。
func (e *env) settle() {
	e.Helper()
	testkit.Eventually(e.T, "イベントの処理", func() bool {
		var n int
		return e.app.DB.QueryRow(e.Context(), `SELECT count(*) FROM kit.inbox`).Scan(&n) == nil && n == e.sent
	})
}

func newID() string { return uuid.NewV7().String() }

func product(name, category string, revision int64, price int64, change func(*catalogv1.ProductChanged)) *catalogv1.ProductChanged {
	p := &catalogv1.ProductChanged{
		ProductId: newID(), Revision: revision, Status: catalogv1.ProductStatus_PRODUCT_STATUS_PUBLISHED,
		Content: &catalogv1.ProductContent{Name: name, Description: "手作りの品です。", CategoryId: category, ImageUrls: []string{"https://img/1", "https://img/2"}},
		Skus:    []*catalogv1.Sku{{Id: newID(), PriceYen: price, Active: true}},
	}
	change(p)
	return p
}

func same(*catalogv1.ProductChanged) {}

func (e *env) search(m *searchv1.SearchProductsRequest) *searchv1.SearchProductsResponse {
	e.Helper()
	r, err := e.c.SearchProducts(e.Context(), connect.NewRequest(m))
	if err != nil {
		e.Fatal(err)
	}
	return r.Msg
}

func names(list []*searchv1.ProductHit) (res []string) {
	for _, p := range list {
		res = append(res, p.GetName())
	}
	return res
}

// want は、見つかった商品の並びを確かめる。
func (e *env) want(what string, m *searchv1.SearchProductsRequest, want ...string) {
	e.Helper()
	if got := e.search(m); !slices.Equal(names(got.GetProducts()), want) || got.GetTotal() != int64(len(want)) {
		e.Fatalf("%s: got %v（%d 件）, want %v", what, names(got.GetProducts()), got.GetTotal(), want)
	}
}

func TestSearch(t *testing.T) {
	e := start(t)
	cup := product("藍染めのカップ", cups, 1, 3000, func(p *catalogv1.ProductChanged) {
		p.Skus = append(p.Skus, &catalogv1.Sku{Id: newID(), PriceYen: 5000, Active: true}, &catalogv1.Sku{Id: newID(), PriceYen: 1})
	})
	plate := product("白い皿", tableware, 1, 2000, func(p *catalogv1.ProductChanged) { p.Content.Description = "カップに合います。" })
	yokan := product("羊羹", sweets, 1, 800, same)
	draft := product("下書きのカップ", cups, 1, 100, func(p *catalogv1.ProductChanged) { p.Status = catalogv1.ProductStatus_PRODUCT_STATUS_DRAFT })
	closed := product("退店した店のカップ", cups, 1, 100, same)
	// 商品や在庫が、店舗の承認より先に届いてもよい
	e.publish("a", &inventoryv1.StockChanged{SkuId: cup.GetSkus()[0].GetId(), Available: 3, Revision: 2})
	for _, p := range []*catalogv1.ProductChanged{cup, plate, draft} {
		e.publish("a", p)
	}
	e.publish("a", &inventoryv1.StockChanged{SkuId: cup.GetSkus()[0].GetId(), Available: 0, Revision: 1})
	e.publish("b", &sellerv1.ShopApproved{Revision: 1, Name: "菓子の本舗"})
	e.publish("b", yokan)
	e.publish("c", &sellerv1.ShopClosed{Revision: 2})
	e.publish("c", &sellerv1.ShopApproved{Revision: 1, Name: "カップの店"})
	e.publish("c", closed)
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "うつわ堂"})
	e.settle()
	testkit.Eventually(t, "カテゴリの写し", func() bool { return e.search(&searchv1.SearchProductsRequest{Query: "湯のみ"}).GetTotal() == 1 })

	req := func(change func(*searchv1.SearchProductsRequest)) *searchv1.SearchProductsRequest {
		m := &searchv1.SearchProductsRequest{}
		change(m)
		return m
	}
	const all1, all2, all3 = "羊羹", "白い皿", "藍染めのカップ"
	e.want("新しい順", req(func(*searchv1.SearchProductsRequest) {}), all1, all2, all3)
	e.want("名前にある商品が先", req(func(m *searchv1.SearchProductsRequest) { m.Query = "かっぷ" }), all3, all2)
	e.want("表記の違いと複数の言葉", req(func(m *searchv1.SearchProductsRequest) { m.Query = "ｶｯﾌﾟ　藍" }), all3)
	e.want("店舗名", req(func(m *searchv1.SearchProductsRequest) { m.Query = "うつわ堂" }), all2, all3)
	e.want("上のカテゴリの名前", req(func(m *searchv1.SearchProductsRequest) { m.Query = "食器" }), all2, all3)
	e.want("1文字", req(func(m *searchv1.SearchProductsRequest) { m.Query = "皿" }), all2)
	e.want("ない言葉", req(func(m *searchv1.SearchProductsRequest) { m.Query = "%" }))
	e.want("下のカテゴリも含む", req(func(m *searchv1.SearchProductsRequest) { m.CategoryId = tableware }), all2, all3)
	e.want("店舗", req(func(m *searchv1.SearchProductsRequest) { m.ShopId = "b" }), all1)
	e.want("価格", req(func(m *searchv1.SearchProductsRequest) { m.MinPriceYen, m.MaxPriceYen = 2500, 4000 }), all3)
	e.want("在庫", req(func(m *searchv1.SearchProductsRequest) { m.InStockOnly = true }), all3)
	e.want("安い順", req(func(m *searchv1.SearchProductsRequest) { m.Sort = searchv1.SortOrder_SORT_ORDER_PRICE_ASC }), all1, all2, all3)
	e.want("高い順", req(func(m *searchv1.SearchProductsRequest) { m.Sort = searchv1.SortOrder_SORT_ORDER_PRICE_DESC }), all3, all2, all1)

	r := e.search(req(func(m *searchv1.SearchProductsRequest) { m.CategoryId = cups }))
	if p := r.GetProducts()[0]; r.GetTotal() != 1 || len(r.GetCategories()) != 3 || p.GetMinPriceYen() != 3000 || p.GetMaxPriceYen() != 5000 || p.GetShopName() != "うつわ堂" || p.GetImageUrl() != "https://img/1" || !p.GetInStock() {
		t.Fatalf("got %v", r)
	}
	var got []string
	for token := ""; ; {
		r := e.search(req(func(m *searchv1.SearchProductsRequest) { m.PageSize, m.PageToken = 2, token }))
		got = append(got, names(r.GetProducts())...)
		if token = r.GetNextPageToken(); token == "" {
			break
		}
	}
	if !slices.Equal(got, []string{all1, all2, all3}) {
		t.Fatalf("got %v", got)
	}

	// 名前の変更と、商品の変更を反映する。古い内容では戻さない。
	e.publish("a", &sellerv1.ShopRenamed{Revision: 3, Name: "陶芸工房"})
	newer := proto.CloneOf(plate)
	newer.Revision, newer.Content.Name = 3, "青い皿"
	older := proto.CloneOf(plate)
	older.Revision, older.Status = 2, catalogv1.ProductStatus_PRODUCT_STATUS_STOPPED
	e.publish("a", newer)
	e.publish("a", older)
	e.settle()
	e.want("新しい店舗名", req(func(m *searchv1.SearchProductsRequest) { m.Query = "陶芸 皿" }), "青い皿")
	e.want("古い店舗名", req(func(m *searchv1.SearchProductsRequest) { m.Query = "うつわ堂" }))
	e.publish("a", &sellerv1.ShopSuspended{Revision: 4})
	e.settle()
	e.want("休止中の店舗", req(func(*searchv1.SearchProductsRequest) {}), all1)
}

func TestSearchByReadingAndSynonym(t *testing.T) {
	e := start(t)
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "見本堂"})
	add := func(name, category string, skus ...string) *catalogv1.ProductChanged {
		p := product(name, category, 1, 1000, func(p *catalogv1.ProductChanged) {
			p.Skus = nil
			for _, s := range skus {
				p.Skus = append(p.Skus, &catalogv1.Sku{Id: newID(), Name: s, PriceYen: 1000, Active: s != "廃番の色"})
			}
		})
		e.publish("a", p)
		return p
	}
	const bowl, yunomi, plate, tenugui, dorayaki, bridge, chopsticks = "波もようの茶碗", "細長い湯呑", "藍絵の丸皿", "輪つなぎの手ぬぐい", "つぶあんのどら焼き", "橋の絵はがき", "塗りのはし"
	add(bowl, tableware, "白", "藍")
	add(yunomi, tableware, "小")
	add(plate, tableware, "1枚")
	cloth := add(tenugui, "", "赤", "廃番の色")
	add(dorayaki, sweets, "5個入り")
	add(bridge, "", "1枚")
	add(chopsticks, "", "1膳")
	e.settle()
	testkit.Eventually(t, "カテゴリの写し", func() bool { return e.search(&searchv1.SearchProductsRequest{Query: "食器"}).GetTotal() == 3 })

	for query, want := range map[string][]string{
		"ちゃわん": {bowl}, "チャワン": {bowl}, "お茶碗": {bowl}, "茶わん": {bowl}, "飯碗": {bowl},
		"湯のみ": {yunomi}, "湯呑み": {yunomi}, "ゆのみ": {yunomi},
		"お皿": {plate}, "プレート": {plate}, "おさら": {plate},
		"手拭い": {tenugui}, "てぬぐい": {tenugui}, "赤 手ぬぐい": {tenugui}, "レッド": {tenugui}, "廃番": nil, "白 手ぬぐい": nil,
		"どらやき": {dorayaki}, "お菓子": {dorayaki}, "わがし": {dorayaki},
		"器": {plate, yunomi, bowl},
		// 漢字で探すと、違う漢字の商品は出ない。かなだけの商品は、どちらか分からないので後ろに出す
		"はし": {chopsticks, bridge}, "箸": {chopsticks}, "橋": {bridge, chopsticks},
		"ギフト": nil, "'": nil, `\`: nil, "| & !": nil,
	} {
		e.want(query, &searchv1.SearchProductsRequest{Query: query}, want...)
	}

	// 種類の名前と読みを持つ前の版から上げても、探せるようになる。
	pub := &catalogv1.PublicProduct{Id: cloth.GetProductId()}
	pub.Skus = append(pub.Skus, cloth.GetSkus()[0])
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE products SET full_text = '', tokens = '', text_version = 0`); err != nil {
		t.Fatal(err)
	}
	testkit.Eventually(t, "文の作り直し", func() bool { return e.search(&searchv1.SearchProductsRequest{Query: "ちゃわん"}).GetTotal() == 1 })
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE skus SET name = NULL WHERE product_id = $1`, pub.GetId()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE products SET text_version = 0`); err != nil {
		t.Fatal(err)
	}
	red := func() int64 { return e.search(&searchv1.SearchProductsRequest{Query: "赤"}).GetTotal() }
	testkit.Eventually(t, "名前のない種類", func() bool { return red() == 0 })
	e.catalog.products.Store(pub.GetId(), pub)
	testkit.Eventually(t, "種類の名前の補い", func() bool { return red() == 1 })
}

// 選択肢、続けて書いた言葉、打ち間違い、ローマ字でも見つける。
func TestSearchForgiving(t *testing.T) {
	e := start(t)
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "うつわ まるよし"})
	add := func(name, description, sku string, options ...*catalogv1.ProductOption) *catalogv1.ProductChanged {
		p := product(name, "", 1, 1000, func(p *catalogv1.ProductChanged) {
			p.Content.Description, p.Content.Options, p.Skus[0].Name = description, options, sku
		})
		e.publish("a", p)
		return p
	}
	const bowl, plate, tenugui, konpeito = "波もようの茶碗", "花の丸皿", "輪つなぎの手ぬぐい", "四色の金平糖"
	wrap := &catalogv1.ProductOption{Name: "包装", Choices: []*catalogv1.OptionChoice{{Name: "桐箱"}}, Note: "案内の文"}
	first := add(bowl, "電子レンジで温められます。", "白", &catalogv1.ProductOption{Name: "名入れ"}, wrap)
	add(plate, "平らな皿です。", "藍")
	add(tenugui, "綿100%。", "赤", &catalogv1.ProductOption{Name: "名入れ"})
	add(konpeito, "砂糖の菓子です。", "60g")
	e.settle()

	for query, want := range map[string][]string{
		"名入れ": {tenugui, bowl}, "なまえ": nil, "桐箱": {bowl}, "茶碗 名入れ": {bowl}, "名入れできる茶碗": {bowl}, "案内の文": nil,
		"藍の皿": {plate}, "白い茶碗": {bowl}, "電子レンジで使える茶碗": {bowl}, "電子レンジ対応": {bowl}, "うつわまるよし": {konpeito, tenugui, plate, bowl},
		"tenugui": {tenugui}, "CHAWAN": {bowl},
	} {
		e.want(query, &searchv1.SearchProductsRequest{Query: query}, want...)
	}

	for _, c := range []struct {
		query, suggested string
		similar          []string
	}{
		{"てぬくい", "手ぬぐい", []string{tenugui}},
		{"赤のてぬくい", "赤 手ぬぐい", []string{tenugui}},
		{"茶碗 てぬぐい", "", []string{bowl, tenugui}}, // どちらもあるが、両方に合う商品はない
		{"青い茶碗", "", []string{bowl}},
		{"母の日", "", nil},
		{"パソコン", "", nil},
	} {
		r := e.search(&searchv1.SearchProductsRequest{Query: c.query})
		if r.GetTotal() != 0 || r.GetSuggestedQuery() != c.suggested || !slices.Equal(names(r.GetSimilarProducts()), c.similar) {
			t.Errorf("%s: got %v", c.query, r)
		}
	}
	// 絞り込みで0件になったときは、言葉を直さない。代わりの商品でも、絞り込みは守る。
	if r := e.search(&searchv1.SearchProductsRequest{Query: "手ぬぐい", MinPriceYen: 5000}); r.GetTotal() != 0 || r.GetSuggestedQuery() != "" || len(r.GetSimilarProducts()) != 0 {
		t.Errorf("got %v", r)
	}
	if r := e.search(&searchv1.SearchProductsRequest{Query: "てぬくい", MinPriceYen: 5000}); r.GetSuggestedQuery() != "手ぬぐい" || len(r.GetSimilarProducts()) != 0 {
		t.Errorf("got %v", r)
	}

	// 選択肢を持つ前の版から上げても、探せるようになる。
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE products SET option_names = NULL, text_version = 0 WHERE id = $1`, first.GetProductId()); err != nil {
		t.Fatal(err)
	}
	box := func() int64 { return e.search(&searchv1.SearchProductsRequest{Query: "桐箱"}).GetTotal() }
	testkit.Eventually(t, "選択肢のない商品", func() bool { return box() == 0 })
	e.catalog.products.Store(first.GetProductId(), &catalogv1.PublicProduct{Id: first.GetProductId(), Content: first.GetContent(), Skus: first.GetSkus()})
	testkit.Eventually(t, "選択肢の補い", func() bool { return box() == 1 })
}

// 入力の途中の文字から、言葉、カテゴリ、店舗、商品の候補を返す。
func TestSuggest(t *testing.T) {
	e := start(t)
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "布もの 花川"})
	e.publish("b", &sellerv1.ShopApproved{Revision: 1, Name: "花と器"})
	e.publish("c", &sellerv1.ShopApproved{Revision: 1, Name: "花のない店"})
	const towel, bowl, yokan, hidden = "輪つなぎの手ぬぐい", "花柄の茶碗", "栗羊羹", "手織りの布"
	add := func(shop, name, category, sku string, change func(*catalogv1.ProductChanged)) *catalogv1.ProductChanged {
		p := product(name, category, 1, 1000, func(p *catalogv1.ProductChanged) { p.Skus[0].Name = sku; change(p) })
		e.publish(shop, p)
		return p
	}
	add("a", towel, "", "赤", same)
	add("b", bowl, tableware, "白", same)
	add("b", yokan, sweets, "1本", same)
	add("a", hidden, "", "白", func(p *catalogv1.ProductChanged) { p.Status = catalogv1.ProductStatus_PRODUCT_STATUS_DRAFT })
	e.settle()
	suggest := func(query string) *searchv1.SuggestSearchResponse {
		t.Helper()
		r, err := e.c.SuggestSearch(t.Context(), connect.NewRequest(&searchv1.SuggestSearchRequest{Query: query}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg
	}
	testkit.Eventually(t, "カテゴリの写し", func() bool { return len(suggest("わが").GetCategories()) == 1 })

	for query, want := range map[string][]string{
		"てぬ": {"手ぬぐい"}, "てぬg": {"手ぬぐい"}, "tenu": {"手ぬぐい"}, "手": {"手ぬぐい"}, "赤　てぬ": {"赤 手ぬぐい"}, "白 てぬ": nil, "ており": nil, "%": nil, "": nil,
	} {
		if got := suggest(query).GetQueries(); !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", query, got, want)
		}
	}
	if r := suggest("てぬ"); !slices.Equal(names(r.GetProducts()), []string{towel}) || len(r.GetShops()) != 0 {
		t.Errorf("got %v", r)
	}
	// 名前の途中の言葉でも見つける。商品のない店舗は出さない。途中の空白の有無は問わない。
	if r := suggest("はな"); len(r.GetShops()) != 2 || r.GetShops()[0].GetShopId() != "a" || r.GetShops()[1].GetShopId() != "b" {
		t.Errorf("got %v", r)
	}
	if r := suggest("布ものはな"); len(r.GetShops()) != 1 || r.GetShops()[0].GetName() != "布もの 花川" {
		t.Errorf("got %v", r)
	}
	if r := suggest("食"); len(r.GetCategories()) != 1 || r.GetCategories()[0].GetCategoryId() != tableware {
		t.Errorf("got %v", r)
	}
	if r := suggest("湯の"); len(r.GetCategories()) != 0 { // 商品のないカテゴリ
		t.Errorf("got %v", r)
	}
}

func TestPopularRatedAndRelated(t *testing.T) {
	e := start(t)
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "店"})
	list := []*catalogv1.ProductChanged{product("い", cups, 1, 100, same), product("ろ", cups, 1, 100, same), product("は", sweets, 1, 100, same), product("に", sweets, 1, 100, same)}
	for _, p := range list {
		e.publish("a", p)
	}
	line := func(i int, n int64) *orderv1.OrderLine {
		return &orderv1.OrderLine{ProductId: list[i].GetProductId(), Quantity: n}
	}
	e.publish("", &orderv1.OrderConfirmed{OrderId: newID(), SellerOrders: []*orderv1.SellerOrder{{Lines: []*orderv1.OrderLine{line(0, 1), line(0, 1)}}, {Lines: []*orderv1.OrderLine{line(2, 1)}}}})
	e.publish("", &orderv1.OrderConfirmed{OrderId: newID(), SellerOrders: []*orderv1.SellerOrder{{Lines: []*orderv1.OrderLine{line(1, 5)}}}})
	e.publish("a", &supportv1.ProductRatingChanged{ProductId: list[3].GetProductId(), Revision: 2, ReviewCount: 3, RatingSum: 14})
	e.publish("a", &supportv1.ProductRatingChanged{ProductId: list[3].GetProductId(), Revision: 1, ReviewCount: 1, RatingSum: 1})
	e.publish("a", &supportv1.ProductRatingChanged{ProductId: list[0].GetProductId(), Revision: 1, ReviewCount: 2, RatingSum: 8})
	e.settle()
	testkit.Eventually(t, "人気の順", func() bool {
		return slices.Equal(names(e.search(&searchv1.SearchProductsRequest{Sort: searchv1.SortOrder_SORT_ORDER_POPULAR}).GetProducts()), []string{"ろ", "い", "は", "に"})
	})
	e.want("評価の順", &searchv1.SearchProductsRequest{Sort: searchv1.SortOrder_SORT_ORDER_RATING}, "に", "い", "は", "ろ")
	e.want("評価の下限", &searchv1.SearchProductsRequest{MinRatingX10: 45}, "に")
	if p := e.search(&searchv1.SearchProductsRequest{Query: "に"}).GetProducts()[0]; p.GetRatingX10() != 47 || p.GetReviewCount() != 3 {
		t.Fatalf("got %v", p)
	}
	r, err := e.c.ListRelatedProducts(t.Context(), connect.NewRequest(&searchv1.ListRelatedProductsRequest{ProductId: list[0].GetProductId()}))
	if err != nil || !slices.Equal(names(r.Msg.GetProducts()), []string{"は", "ろ"}) {
		t.Fatalf("got %v %v", r, err)
	}
	for _, m := range []*searchv1.SearchProductsRequest{{PageToken: "x"}, {PageToken: "999999"}, {MinPriceYen: -1}, {MinRatingX10: 51}} {
		if _, err := e.c.SearchProducts(t.Context(), connect.NewRequest(m)); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("%v: got %v", m, err)
		}
	}
}

func TestRecommendedAndBatch(t *testing.T) {
	e := start(t)
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "店"})
	e.publish("b", &sellerv1.ShopClosed{Revision: 1})
	ids := map[string]string{}
	add := func(shop, name, category string, stock int64) {
		p := product(name, category, 1, 100, same)
		ids[name] = p.GetProductId()
		e.publish(shop, p)
		e.publish(shop, &inventoryv1.StockChanged{SkuId: p.GetSkus()[0].GetId(), Available: stock, Revision: 1})
	}
	for _, name := range []string{"椀1", "椀2", "椀3", "椀4"} {
		add("a", name, cups, 5)
	}
	add("a", "売り切れの椀", cups, 0)
	add("a", "菓子1", sweets, 5)
	add("a", "菓子2", sweets, 5)
	add("a", "箸", "", 5)
	add("a", "ふきん", "", 5)
	add("b", "退店した店の椀", cups, 5)
	of := func(list ...string) (res []string) {
		for _, name := range list {
			res = append(res, ids[name])
		}
		return res
	}
	recommend := func(limit int32, from ...string) []string {
		t.Helper()
		r, err := e.c.ListRecommendedProducts(t.Context(), connect.NewRequest(&searchv1.ListRecommendedProductsRequest{ProductIds: of(from...), Limit: limit}))
		if err != nil {
			t.Fatal(err)
		}
		return names(r.Msg.GetProducts())
	}
	want := func(what string, got []string, want ...string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %v, want %v", what, got, want)
		}
	}
	e.settle()
	want("まだ売れていない", recommend(0))
	want("同じカテゴリ", recommend(0, "椀1"), "椀4", "椀3", "椀2")
	want("先に渡した商品ほど重く、カテゴリは混ぜる", recommend(3, "椀1", "菓子1"), "椀4", "菓子2", "椀3")
	want("カテゴリのない商品だけ", recommend(0, "箸"))

	order := func(list ...string) {
		o := &orderv1.SellerOrder{}
		for _, id := range of(list...) {
			o.Lines = append(o.Lines, &orderv1.OrderLine{ProductId: id, Quantity: 1})
		}
		e.publish("", &orderv1.OrderConfirmed{OrderId: newID(), SellerOrders: []*orderv1.SellerOrder{o}})
	}
	order("椀1", "箸")
	order("椀1", "箸", "椀2")
	order("箸")
	e.settle()
	want("一緒に買われた商品が先", recommend(3, "椀1"), "箸", "椀2", "椀4")
	testkit.Eventually(t, "人気の順", func() bool { return slices.Equal(recommend(0), []string{"箸", "椀1", "椀2"}) })

	batch := of("箸", "売り切れの椀", "退店した店の椀", "椀1", "箸")
	r, err := e.c.BatchGetProducts(t.Context(), connect.NewRequest(&searchv1.BatchGetProductsRequest{ProductIds: append(batch, newID())}))
	if err != nil {
		t.Fatal(err)
	}
	want("渡した順", names(r.Msg.GetProducts()), "箸", "売り切れの椀", "椀1")
	if r.Msg.GetProducts()[0].GetInStock() != true || r.Msg.GetProducts()[1].GetInStock() != false {
		t.Fatalf("在庫: got %v", r.Msg)
	}
	for _, list := range [][]string{{"x"}, slices.Repeat([]string{newID()}, 101)} {
		if _, err := e.c.BatchGetProducts(t.Context(), connect.NewRequest(&searchv1.BatchGetProductsRequest{ProductIds: list})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("got %v", err)
		}
	}
	if _, err := e.c.ListRecommendedProducts(t.Context(), connect.NewRequest(&searchv1.ListRecommendedProductsRequest{ProductIds: slices.Repeat([]string{newID()}, 21)})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("got %v", err)
	}
}

func TestSearchForEachPerson(t *testing.T) {
	e := start(t)
	ids := map[string]string{}
	for _, shop := range []string{"a", "b", "c"} {
		e.publish(shop, &sellerv1.ShopApproved{Revision: 1, Name: "店" + shop})
	}
	add := func(shop, name, category string, price int64) {
		p := product(name, category, 1, price, func(p *catalogv1.ProductChanged) {
			if name == "箱" {
				p.Content.Description = "椀を入れます。"
			}
		})
		ids[name] = p.GetProductId()
		e.publish(shop, p)
	}
	add("c", "売れた椀", tableware, 900)
	add("a", "見た椀", cups, 8000)
	add("b", "見た菓子", sweets, 500)
	add("c", "高い椀", cups, 9000)
	add("c", "安い椀", cups, 900)
	add("a", "同じ店の椀", tableware, 900)
	add("c", "菓子の椀", sweets, 500)
	add("c", "箱", cups, 8000)
	order := func(n int64, list ...string) {
		o := &orderv1.SellerOrder{}
		for _, name := range list {
			o.Lines = append(o.Lines, &orderv1.OrderLine{ProductId: ids[name], Quantity: n})
		}
		e.publish("", &orderv1.OrderConfirmed{OrderId: newID(), SellerOrders: []*orderv1.SellerOrder{o}})
	}
	order(50, "売れた椀")
	e.settle()
	bowls := func(liked ...string) *searchv1.SearchProductsRequest {
		m := &searchv1.SearchProductsRequest{Query: "椀"}
		for _, name := range liked {
			m.LikedProductIds = append(m.LikedProductIds, ids[name])
		}
		return m
	}
	testkit.Eventually(t, "人気の順", func() bool { return e.search(bowls()).GetProducts()[0].GetName() == "売れた椀" })
	e.want("見ていない人", bowls(), "売れた椀", "菓子の椀", "同じ店の椀", "安い椀", "高い椀", "見た椀", "箱")
	// よく売れた商品は追い越さない。言葉が商品名にない「箱」は、近くても後ろのまま。
	e.want("椀を見た人", bowls("見た椀"), "売れた椀", "見た椀", "高い椀", "同じ店の椀", "安い椀", "菓子の椀", "箱")
	e.want("先にあるものほど重い", bowls("見た菓子", "見た椀"), "売れた椀", "菓子の椀", "見た椀", "高い椀", "同じ店の椀", "安い椀", "箱")

	m := bowls("見た椀")
	m.Sort = searchv1.SortOrder_SORT_ORDER_PRICE_DESC
	e.want("選んだ並べ方は変えない", m, "高い椀", "箱", "見た椀", "同じ店の椀", "安い椀", "売れた椀", "菓子の椀")
	m = bowls("見た椀")
	m.Query, m.CategoryId = "", tableware
	e.want("言葉のない一覧", m, "売れた椀", "見た椀", "箱", "高い椀", "同じ店の椀", "安い椀")

	order(1, "見た菓子", "安い椀")
	e.settle()
	testkit.Eventually(t, "人気の更新", func() bool {
		return e.search(&searchv1.SearchProductsRequest{Query: "椀", Sort: searchv1.SortOrder_SORT_ORDER_POPULAR}).GetProducts()[1].GetName() == "安い椀"
	})
	e.want("一緒に買われた商品", bowls("見た菓子"), "売れた椀", "菓子の椀", "安い椀", "同じ店の椀", "高い椀", "見た椀", "箱")

	var got []string
	for m := bowls("見た椀"); ; {
		m.PageSize = 2
		r := e.search(m)
		got = append(got, names(r.GetProducts())...)
		if m.PageToken = r.GetNextPageToken(); m.PageToken == "" {
			break
		}
	}
	if want := names(e.search(bowls("見た椀")).GetProducts()); !slices.Equal(got, want) {
		t.Fatalf("ページに分けると並びが変わります: got %v, want %v", got, want)
	}
	for _, list := range [][]string{{"x"}, slices.Repeat([]string{newID()}, 21)} {
		if _, err := e.c.SearchProducts(t.Context(), connect.NewRequest(&searchv1.SearchProductsRequest{LikedProductIds: list})); connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Errorf("got %v", err)
		}
	}
	e.want("なくなった商品だけ", &searchv1.SearchProductsRequest{Query: "箱", LikedProductIds: []string{newID()}}, "箱")
}

// 在庫と商品の知らせがどの順で、同時に届いても、買えるかどうかが正しく写る。
func TestInStock(t *testing.T) {
	e := start(t)
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "うつわ堂"})
	stock := func(s *catalogv1.Sku, available, revision int64) {
		e.publish("a", &inventoryv1.StockChanged{SkuId: s.GetId(), Available: available, Revision: revision})
	}
	two := func(p *catalogv1.ProductChanged) {
		p.Skus = append(p.Skus, &catalogv1.Sku{Id: newID(), PriceYen: 1000, Active: true})
	}
	check := func(what string, want ...string) {
		e.Helper()
		e.settle()
		e.want(what, &searchv1.SearchProductsRequest{InStockOnly: true}, want...)
	}

	plate, cup := product("皿", tableware, 1, 1000, two), product("湯のみ", cups, 1, 1000, two)
	stock(plate.GetSkus()[1], 2, 1) // 商品より先
	e.publish("a", plate)
	e.publish("a", cup)
	stock(cup.GetSkus()[0], 1, 1)
	check("どちらが先でも", "湯のみ", "皿")
	stock(cup.GetSkus()[0], 0, 2)
	check("売り切れ", "皿")
	stock(cup.GetSkus()[1], 5, 1)
	check("別の種類の入荷", "湯のみ", "皿")
	ended := proto.CloneOf(plate)
	ended.Revision, ended.Skus[1].Active = 2, false
	e.publish("a", ended)
	check("在庫のある種類の販売終了", "湯のみ")

	for range 40 {
		p := product("豆皿", tableware, 1, 1000, two)
		stock(p.GetSkus()[0], 1, 1)
		e.publish("a", p)
		stock(p.GetSkus()[1], 1, 1)
		stock(p.GetSkus()[0], 0, 2)
	}
	e.settle()
	if got := e.search(&searchv1.SearchProductsRequest{InStockOnly: true}).GetTotal(); got != 41 {
		t.Fatalf("在庫のある商品が %d 件。want 41", got)
	}
}

func withOptions(options ...*catalogv1.ProductOption) func(*catalogv1.ProductChanged) {
	return func(p *catalogv1.ProductChanged) { p.Content.Options = options }
}

func TestGiftServices(t *testing.T) {
	e := start(t)
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "うつわ堂"})
	noshi := &catalogv1.ProductOption{Name: "熨斗", Choices: []*catalogv1.OptionChoice{{Name: "お祝い"}}}
	engraving := &catalogv1.ProductOption{Name: "名入れ"}
	both := product("両方の皿", tableware, 1, 1000, withOptions(noshi, engraving))
	e.publish("a", both)
	e.publish("a", product("のしの皿", tableware, 1, 1000, withOptions(&catalogv1.ProductOption{Name: "包装", Choices: []*catalogv1.OptionChoice{{Name: "のし付きの包装"}, {Name: "名入れなし"}}})))
	e.publish("a", product("名入れの皿と書いただけ", tableware, 1, 1000, withOptions(&catalogv1.ProductOption{Name: "たのしい色"})))
	e.settle()
	const (
		E = searchv1.GiftService_GIFT_SERVICE_ENGRAVING
		N = searchv1.GiftService_GIFT_SERVICE_NOSHI
	)
	e.want("のし", &searchv1.SearchProductsRequest{GiftServices: []searchv1.GiftService{N}}, "のしの皿", "両方の皿")
	e.want("名入れ", &searchv1.SearchProductsRequest{Query: "皿", GiftServices: []searchv1.GiftService{E}}, "両方の皿")
	e.want("両方", &searchv1.SearchProductsRequest{GiftServices: []searchv1.GiftService{E, N}}, "両方の皿")

	changed := proto.CloneOf(both)
	changed.Revision, changed.Content.Options = 2, []*catalogv1.ProductOption{noshi}
	e.publish("a", changed)
	e.settle()
	e.want("やめた名入れ", &searchv1.SearchProductsRequest{GiftServices: []searchv1.GiftService{E}})

	_, err := e.c.SearchProducts(t.Context(), connect.NewRequest(&searchv1.SearchProductsRequest{GiftServices: []searchv1.GiftService{9}}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("知らない値: %v", err)
	}
}

func (e *env) words(kind authn.Kind, roles ...string) searchv1connect.WordServiceClient {
	return searchv1connect.NewWordServiceClient(http.DefaultClient, e.url, testkit.As(authn.Principal{Subject: "s", Kind: kind, Roles: roles}))
}

func TestSearchedWordsAndSynonyms(t *testing.T) {
	e := start(t)
	ctx := t.Context()
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "菓子司"})
	e.publish("a", product("金平糖", sweets, 1, 500, same))
	e.publish("a", product("花柄の皿", tableware, 1, 500, same))
	e.settle()
	for _, q := range []string{"甘いもの", "甘いもの", "金平糖", "皿　ふわもこ", " ", "090-1234-5678", "a@example.com", "〒123ー4567"} {
		if _, err := e.c.RecordSearch(ctx, connect.NewRequest(&searchv1.RecordSearchRequest{Query: q})); err != nil {
			t.Fatal(err)
		}
	}
	staff := e.words(authn.KindStaff, "product_reviewer")
	list := func(m *searchv1.ListSearchedWordsRequest) []*searchv1.SearchedWord {
		t.Helper()
		r, err := staff.ListSearchedWords(ctx, connect.NewRequest(m))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg.GetWords()
	}
	check := func(w *searchv1.SearchedWord, query string, searches, misses, now int64, missing ...string) {
		t.Helper()
		if w.GetQuery() != query || w.GetSearches() != searches || w.GetMisses() != misses || w.GetProductsNow() != now || !slices.Equal(w.GetMissingTerms(), missing) {
			t.Fatalf("got %v", w)
		}
	}
	all := list(&searchv1.ListSearchedWordsRequest{})
	if len(all) != 3 {
		t.Fatalf("got %v", all)
	}
	missed := list(&searchv1.ListSearchedWordsRequest{MissedOnly: true, Days: 1})
	if len(missed) != 2 {
		t.Fatalf("got %v", missed)
	}
	check(missed[0], "甘いもの", 2, 2, 0, "甘いもの")
	check(missed[1], "皿 ふわもこ", 1, 1, 0, "ふわもこ")
	if got := missed[0].GetLastSearchedOn(); got != time.Now().In(time.FixedZone("", 9*3600)).Format(time.DateOnly) {
		t.Fatalf("最後の日: %s", got)
	}
	first, err := staff.ListSearchedWords(ctx, connect.NewRequest(&searchv1.ListSearchedWordsRequest{PageSize: 2}))
	if err != nil || first.Msg.GetNextPageToken() == "" {
		t.Fatalf("続き: %v %v", first, err)
	}
	if rest := list(&searchv1.ListSearchedWordsRequest{PageSize: 2, PageToken: first.Msg.GetNextPageToken()}); len(rest) != 1 {
		t.Fatalf("続き: %v", rest)
	}

	// 足すとすぐに見つかり、狭い言葉からは広がらない。
	made, err := staff.CreateSynonym(ctx, connect.NewRequest(&searchv1.CreateSynonymRequest{Content: &searchv1.SynonymContent{Words: []string{"甘いもの"}, Narrower: []string{"金平糖"}}}))
	if err != nil {
		t.Fatal(err)
	}
	e.want("足した言い換え", &searchv1.SearchProductsRequest{Query: "甘いもの"}, "金平糖")
	check(list(&searchv1.ListSearchedWordsRequest{MissedOnly: true})[0], "甘いもの", 2, 2, 1)
	id := made.Msg.GetSynonym().GetId()
	if _, err := staff.UpdateSynonym(ctx, connect.NewRequest(&searchv1.UpdateSynonymRequest{Id: id, Content: &searchv1.SynonymContent{Words: []string{"ふわもこ", "花柄"}}})); err != nil {
		t.Fatal(err)
	}
	e.want("直した言い換え", &searchv1.SearchProductsRequest{Query: "皿 ふわもこ"}, "花柄の皿")
	e.want("直す前の言い換え", &searchv1.SearchProductsRequest{Query: "甘いもの"})
	r, err := staff.ListSynonyms(ctx, connect.NewRequest(&searchv1.ListSynonymsRequest{}))
	if err != nil || len(r.Msg.GetSynonyms()) < 50 || r.Msg.GetSynonyms()[0].GetId() != id || !r.Msg.GetSynonyms()[1].GetBuiltIn() {
		t.Fatalf("一覧: %v", err)
	}
	if _, err := staff.DeleteSynonym(ctx, connect.NewRequest(&searchv1.DeleteSynonymRequest{Id: id})); err != nil {
		t.Fatal(err)
	}
	e.want("消した言い換え", &searchv1.SearchProductsRequest{Query: "皿 ふわもこ"})
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM kit.audit_log WHERE action LIKE 'synonym.%' AND target = $1`, id).Scan(&n); err != nil || n != 3 {
		t.Fatalf("操作の記録が %d 件: %v", n, err)
	}

	// 別の台で足されたものも、読み直して使う。
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO synonyms (id, words, narrower) VALUES ($1, '{きらきら}', '{金平糖}')`, newID()); err != nil {
		t.Fatal(err)
	}
	if err := (&search.WordHandler{DB: e.app.DB}).Load(ctx); err != nil {
		t.Fatal(err)
	}
	e.want("別の台で足した言い換え", &searchv1.SearchProductsRequest{Query: "きらきら"}, "金平糖")

	// 90日より前の記録は消える。
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO searched_words VALUES (current_date - 95, '昔の言葉', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	testkit.Eventually(t, "古い記録の削除", func() bool {
		return e.app.DB.QueryRow(ctx, `SELECT count(*) FROM searched_words WHERE query = '昔の言葉'`).Scan(&n) == nil && n == 0
	})

	code := func(what string, err error, want connect.Code) {
		t.Helper()
		if connect.CodeOf(err) != want {
			t.Fatalf("%s: %v", what, err)
		}
	}
	for what, c := range map[string]*searchv1.SynonymContent{
		"1つだけ": {Words: []string{"皿"}}, "空白": {Words: []string{"藍 皿", "青皿"}}, "重なり": {Words: []string{"カゴ", "かご"}}, "長すぎ": {Words: []string{"皿", strings.Repeat("あ", 31)}}, "空": {Narrower: []string{"皿"}},
	} {
		_, err := staff.CreateSynonym(ctx, connect.NewRequest(&searchv1.CreateSynonymRequest{Content: c}))
		code(what, err, connect.CodeInvalidArgument)
	}
	_, err = staff.DeleteSynonym(ctx, connect.NewRequest(&searchv1.DeleteSynonymRequest{Id: id}))
	code("もうない言い換え", err, connect.CodeNotFound)
	for _, other := range []searchv1connect.WordServiceClient{e.words(authn.KindSeller), e.words(authn.KindGuest), e.words(authn.KindStaff, "support")} {
		_, err = other.ListSearchedWords(ctx, connect.NewRequest(&searchv1.ListSearchedWordsRequest{}))
		code("権限", err, connect.CodePermissionDenied)
		_, err = other.ListSynonyms(ctx, connect.NewRequest(&searchv1.ListSynonymsRequest{}))
		code("権限", err, connect.CodePermissionDenied)
		_, err = other.CreateSynonym(ctx, connect.NewRequest(&searchv1.CreateSynonymRequest{}))
		code("権限", err, connect.CodePermissionDenied)
		_, err = other.DeleteSynonym(ctx, connect.NewRequest(&searchv1.DeleteSynonymRequest{Id: id}))
		code("権限", err, connect.CodePermissionDenied)
	}
	seller := searchv1connect.NewSearchServiceClient(http.DefaultClient, e.url, testkit.As(authn.Principal{Subject: "x", Kind: authn.KindSeller}))
	_, err = seller.RecordSearch(ctx, connect.NewRequest(&searchv1.RecordSearchRequest{Query: "皿"}))
	code("お客さま以外の記録", err, connect.CodePermissionDenied)
}

func TestSitemap(t *testing.T) {
	e := start(t)
	ctx := t.Context()
	h := &search.Handler{DB: e.app.DB, SitemapSize: 2}
	sitemap := func() *searchv1.GetSitemapResponse {
		t.Helper()
		r, err := h.GetSitemap(ctx, connect.NewRequest(&searchv1.GetSitemapRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		return r.Msg
	}
	if r := sitemap(); len(r.GetShopIds())+len(r.GetProductPageTokens())+len(r.GetCategoryIds()) != 0 {
		t.Fatalf("商品がないとき: %v", r)
	}
	// 店舗 a には湯のみが3つと下書き、b には休止中の店舗の菓子がある。c には商品がない。
	var cupIDs []string
	var first *catalogv1.ProductChanged
	for _, name := range []string{"一", "二", "三"} {
		p := product(name, cups, 1, 1000, same)
		cupIDs = append(cupIDs, p.GetProductId())
		first = cmp.Or(first, p)
		e.publish("a", p)
	}
	e.publish("a", product("下書き", cups, 1, 1000, func(p *catalogv1.ProductChanged) { p.Status = catalogv1.ProductStatus_PRODUCT_STATUS_DRAFT }))
	e.publish("b", product("菓子", sweets, 1, 1000, same))
	e.publish("a", &sellerv1.ShopApproved{Revision: 1, Name: "うつわ堂"})
	e.publish("b", &sellerv1.ShopApproved{Revision: 1, Name: "菓子司"})
	e.publish("b", &sellerv1.ShopSuspended{Revision: 2})
	e.publish("c", &sellerv1.ShopApproved{Revision: 1, Name: "開いたばかりの店"})
	e.settle()
	testkit.Eventually(t, "カテゴリの写し", func() bool { return len(sitemap().GetCategoryIds()) > 0 })

	r := sitemap()
	slices.Sort(cupIDs)
	if !slices.Equal(r.GetShopIds(), []string{"a"}) || !slices.Equal(r.GetCategoryIds(), []string{tableware, cups}) || !slices.Equal(r.GetProductPageTokens(), []string{cupIDs[0], cupIDs[2]}) {
		t.Fatalf("got %v", r)
	}
	list := func() map[string]*searchv1.SitemapProduct {
		t.Helper()
		res := map[string]*searchv1.SitemapProduct{}
		for _, token := range sitemap().GetProductPageTokens() {
			r, err := h.ListSitemapProducts(ctx, connect.NewRequest(&searchv1.ListSitemapProductsRequest{PageToken: token}))
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range r.Msg.GetProducts() {
				if res[p.GetProductId()] != nil {
					t.Fatalf("2回出た商品: %v", p)
				}
				res[p.GetProductId()] = p
			}
		}
		return res
	}
	before := list()
	p := before[first.GetProductId()]
	if len(before) != 3 || p.GetImageUrl() != "https://img/1" || time.Since(p.GetUpdatedAt().AsTime()).Abs() > time.Minute {
		t.Fatalf("got %v", before)
	}

	// 買えるかどうかが変わったときだけ、時刻が変わる。
	updated := func() time.Time { t.Helper(); return list()[first.GetProductId()].GetUpdatedAt().AsTime() }
	stock := func(revision, available int64) {
		e.publish("a", &inventoryv1.StockChanged{SkuId: first.GetSkus()[0].GetId(), Available: available, Revision: revision})
		e.settle()
	}
	stock(1, 5)
	arrived := updated()
	if !arrived.After(p.GetUpdatedAt().AsTime()) {
		t.Fatal("入荷しても時刻が変わりません")
	}
	stock(2, 4)
	if !updated().Equal(arrived) {
		t.Fatal("残りの数だけで時刻が変わりました")
	}
	// 時刻を持つ前からある商品は、うその時刻を返さない。
	if _, err := e.app.DB.Exec(ctx, `UPDATE products SET updated_at = NULL`); err != nil {
		t.Fatal(err)
	}
	if got := list()[first.GetProductId()]; got.GetUpdatedAt() != nil {
		t.Fatalf("got %v", got)
	}

	if _, err := e.c.GetSitemap(ctx, connect.NewRequest(&searchv1.GetSitemapRequest{})); err != nil {
		t.Fatal(err)
	}
	_, err := e.c.ListSitemapProducts(ctx, connect.NewRequest(&searchv1.ListSitemapProductsRequest{}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("空の page_token: %v", err)
	}
}
