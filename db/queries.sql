-- 商品と名前の変更が同時に来ても、古い名前の文を残さないように、作り直しを1つずつ行う。
-- name: LockIndex :exec
SELECT pg_advisory_xact_lock(hashtextextended('search.index', 0));

-- name: SetShopName :execrows
INSERT INTO shops (shop_id, name, name_revision) VALUES ($1, $2, $3)
ON CONFLICT (shop_id) DO UPDATE SET name = excluded.name, name_revision = excluded.name_revision WHERE shops.name_revision < excluded.name_revision;

-- name: SetShopActive :exec
INSERT INTO shops (shop_id, active, revision) VALUES ($1, $2, $3)
ON CONFLICT (shop_id) DO UPDATE SET active = excluded.active, revision = excluded.revision WHERE shops.revision < excluded.revision;

-- name: GetShopName :one
SELECT coalesce((SELECT name FROM shops WHERE shop_id = $1), '')::text;

-- name: ListCategories :many
SELECT * FROM categories ORDER BY id;

-- name: SetCategory :execrows
INSERT INTO categories (id, name, parent_id) VALUES ($1, $2, $3)
ON CONFLICT (id) DO UPDATE SET name = excluded.name, parent_id = excluded.parent_id
WHERE categories.name <> excluded.name OR categories.parent_id <> excluded.parent_id;

-- name: SaveProduct :execrows
INSERT INTO products (id, shop_id, revision, published, name, description, category_id, image_url, min_price_yen, max_price_yen, option_names, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, sqlc.arg(option_names)::text[], sqlc.arg(updated_at)::timestamptz)
ON CONFLICT (id) DO UPDATE SET revision = excluded.revision, published = excluded.published, name = excluded.name, description = excluded.description,
    category_id = excluded.category_id, image_url = excluded.image_url, min_price_yen = excluded.min_price_yen, max_price_yen = excluded.max_price_yen,
    option_names = excluded.option_names, updated_at = greatest(products.updated_at, excluded.updated_at)
WHERE products.revision < excluded.revision;

-- name: SaveSku :exec
INSERT INTO skus (id, product_id, active, name) VALUES ($1, $2, $3, sqlc.arg(name)::text)
ON CONFLICT (id) DO UPDATE SET active = excluded.active, name = excluded.name;

-- 名前を受け取る前からあるSKUだけを埋める。後から届いた新しい名前は、上書きしない。
-- name: FillSkuName :exec
UPDATE skus SET name = sqlc.arg(name)::text WHERE id = $1 AND name IS NULL;

-- name: ListSkuNames :many
SELECT name::text FROM skus WHERE product_id = $1 AND active AND name <> '' ORDER BY id;

-- 選択肢を受け取る前からある商品だけを埋める。後から届いた新しい内容は、上書きしない。
-- name: FillOptionNames :exec
UPDATE products SET option_names = sqlc.arg(option_names)::text[] WHERE id = $1 AND option_names IS NULL;

-- catalog が返すのは、公開中で、店舗が営業中の商品だけ。
-- name: ListProductsWithoutNames :many
SELECT p.id FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active
WHERE p.published AND (p.option_names IS NULL OR EXISTS (SELECT FROM skus k WHERE k.product_id = p.id AND k.active AND k.name IS NULL)) ORDER BY p.id;

-- name: LockProduct :one
SELECT id, shop_id, name, description, category_id, coalesce(option_names, '{}')::text[] AS option_names FROM products WHERE id = $1 FOR UPDATE;

-- name: ListShopProducts :many
SELECT id FROM products WHERE shop_id = $1 ORDER BY id;

-- name: ListAllProducts :many
SELECT id FROM products ORDER BY id;

-- name: ListOldTextProducts :many
SELECT id FROM products WHERE text_version < sqlc.arg(version) ORDER BY id LIMIT sqlc.arg(max_rows);

-- name: SetText :exec
UPDATE products SET name_text = $2, full_text = $3, tokens = array_to_tsvector(sqlc.arg(tokens)::text[]), text_version = $4, gift_services = sqlc.arg(gift_services)::text[] WHERE id = $1;

-- name: DeleteWords :exec
DELETE FROM words WHERE product_id = $1;

-- name: AddWords :exec
INSERT INTO words (product_id, word, reading) SELECT $1, unnest(sqlc.arg(words)::text[]), unnest(sqlc.arg(readings)::text[]);

-- 公開中の商品に出てくる言葉と、それがある商品の数。短すぎる言葉は返さない。
-- name: ListWords :many
SELECT w.word, w.reading, count(*) AS products
FROM words w JOIN products p ON p.id = w.product_id JOIN shops s ON s.shop_id = p.shop_id AND s.active
WHERE p.published AND p.min_price_yen > 0 AND (sqlc.arg(shop_id)::text = '' OR p.shop_id = sqlc.arg(shop_id)) AND length(w.reading) >= sqlc.arg(min_length)::int
GROUP BY w.word, w.reading ORDER BY w.word, w.reading;

-- name: SetStock :exec
INSERT INTO stocks (sku_id, available, revision) VALUES ($1, $2, $3)
ON CONFLICT (sku_id) DO UPDATE SET available = excluded.available, revision = excluded.revision WHERE stocks.revision < excluded.revision;

-- 同じSKUの在庫と商品の知らせを同時に処理しても、互いの変更を見落とさないように、SKUごとに1つずつ行う。
-- 止め合わないように、商品を占有する前に、IDの順に呼ぶ。
-- name: LockSku :exec
SELECT pg_advisory_xact_lock(hashtextextended('search.sku.' || sqlc.arg(sku_id)::text, 0));

-- name: FindSkuProduct :many
SELECT product_id FROM skus WHERE id = $1;

-- 買えるSKUが1つでもあるかを、商品に写す。先に LockProduct で占有しておく。
-- name: RefreshInStock :exec
UPDATE products p SET in_stock = t.in_stock, updated_at = greatest(p.updated_at, sqlc.arg(changed_at)::timestamptz)
FROM (SELECT EXISTS (SELECT FROM skus k JOIN stocks s ON s.sku_id = k.id WHERE k.product_id = sqlc.arg(id) AND k.active AND s.available > 0) AS in_stock) AS t
WHERE p.id = sqlc.arg(id) AND p.in_stock <> t.in_stock;

-- name: SetRating :exec
INSERT INTO ratings (product_id, revision, review_count, rating_sum) VALUES ($1, $2, $3, $4)
ON CONFLICT (product_id) DO UPDATE SET revision = excluded.revision, review_count = excluded.review_count, rating_sum = excluded.rating_sum
WHERE ratings.revision < excluded.revision;

-- name: AddPurchase :exec
INSERT INTO purchases (order_id, product_id, units, bought_at) VALUES ($1, $2, $3, $4)
ON CONFLICT (order_id, product_id) DO UPDATE SET units = purchases.units + excluded.units;

-- name: DeleteOldPurchases :exec
DELETE FROM purchases WHERE bought_at < $1;

-- name: RefreshPopularity :exec
UPDATE products p SET popularity = t.units
FROM (
    SELECT q.id, coalesce((SELECT sum(b.units) FROM purchases b WHERE b.product_id = q.id AND b.bought_at >= sqlc.arg(since)), 0)::bigint AS units FROM products q
) AS t
WHERE p.id = t.id AND p.popularity <> t.units;

-- 条件に合う商品を1回だけ選び、そのページの商品のIDと、カテゴリで絞る前のカテゴリごとの件数を、まとめて返す。中身は ListProductsByIDs で取る。
--
-- query で索引を引く。2文字までの言葉は、それだけで正しく探せる。
-- 3文字以上の言葉（has_long_term）は、離れた場所にある文字の組にも当たるので、terms の文字そのものか、同じ順番の alternatives（読みと言い換え）があることを確かめる。
-- tokens は大きく、1件ずつ読むと遅い。alternatives と product_names に合う商品は、索引だけで先に選んでおく（other_hits と name_hits）。
-- 並べ方は、大きい順に並べる2つの数（key1、key2）にし、最後に新しい順で揃える。
-- liked（見た商品など）があれば、近さを 0 から 1 で付ける。先にあるものほど重い。
--   同じカテゴリで値段も近い: 0.5、一緒に買われている（5回で頭打ち）: 0.3、同じ店舗: 0.2
-- 近さは売れた数と合わせて使い、近さ 1 は、売れた数の約20倍（e の3乗）にあたる。よく売れている商品を、少し近いだけの商品が追い越さない。
-- name: SearchProducts :one
WITH liked AS (
    SELECT p.id, p.category_id, p.shop_id, p.min_price_yen, (1.0 / t.place / sum(1.0 / t.place) OVER ())::float8 AS weight
    FROM unnest(sqlc.arg(liked_ids)::uuid[]) WITH ORDINALITY AS t(id, place) JOIN products p ON p.id = t.id
), liked_categories AS (
    -- 値段は、比で近さを測るので、対数の平均にする。
    SELECT category_id, sum(weight) AS weight, sum(weight * ln(min_price_yen)) / sum(weight) AS price
    FROM liked WHERE category_id <> '' AND min_price_yen > 0 GROUP BY category_id
), liked_shops AS (
    SELECT shop_id, sum(weight) AS weight FROM liked GROUP BY shop_id
), pairs AS (
    SELECT l.id, l.weight, b.product_id, count(*) AS times
    FROM liked l JOIN purchases a ON a.product_id = l.id JOIN purchases b ON b.order_id = a.order_id AND b.product_id <> a.product_id
    GROUP BY l.id, l.weight, b.product_id
), together AS (
    SELECT product_id, sum(weight * least(times, 5) / 5) AS weight FROM pairs GROUP BY product_id
), other_hits AS MATERIALIZED (
    SELECT q.id, array_agg(t.place) AS places
    FROM unnest(sqlc.arg(alternatives)::text[]) WITH ORDINALITY AS t(expr, place) JOIN products q ON q.published AND q.tokens @@ t.expr::tsquery
    WHERE t.expr <> '' GROUP BY q.id
), name_hits AS MATERIALIZED (
    SELECT q.id, array_agg(t.place) AS places
    FROM unnest(sqlc.arg(product_names)::text[]) WITH ORDINALITY AS t(expr, place) JOIN products q ON q.published AND q.tokens @@ t.expr::tsquery
    WHERE t.expr <> '' AND sqlc.arg(sort)::text = 'relevance' GROUP BY q.id
), hits AS MATERIALIZED (
    SELECT p.id, p.category_id,
        CASE sqlc.arg(sort)
            -- 商品名に、入れた言葉そのものがある商品、読みか言い換えがある商品、ほかの商品の順にする。
            WHEN 'relevance' THEN coalesce((
                SELECT sum(CASE WHEN strpos(p.name_text, t.term) > 0 THEN 2 WHEN t.place = ANY(nh.places) THEN 1 ELSE 0 END)
                FROM unnest(sqlc.arg(terms)::text[]) WITH ORDINALITY AS t(term, place)), 0)
            WHEN 'price_asc' THEN -p.min_price_yen
            WHEN 'price_desc' THEN p.min_price_yen
            WHEN 'rating' THEN coalesce(r.rating_sum::float8 / r.review_count, 0)
            WHEN 'popular' THEN p.popularity
            ELSE 0 END::float8 AS key1,
        CASE sqlc.arg(sort)
            WHEN 'relevance' THEN ln(1 + p.popularity::float8) + 3 * (
                coalesce(0.5 * lc.weight * exp(-abs(ln(p.min_price_yen::float8) - lc.price)), 0) + coalesce(0.3 * g.weight, 0) + coalesce(0.2 * ls.weight, 0))
            WHEN 'rating' THEN coalesce(r.review_count, 0)
            ELSE 0 END::float8 AS key2
    FROM (
        -- OFFSET 0 は、ほかの表とつなぐ都合で、索引の代わりに tokens を1件ずつ読む計画が選ばれるのを防ぐ。
        SELECT c.* FROM products c
        WHERE c.published AND c.min_price_yen > 0
            AND (sqlc.arg(query)::text = '' OR c.tokens @@ sqlc.arg(query)::text::tsquery)
            AND (sqlc.arg(shop_id)::text = '' OR c.shop_id = sqlc.arg(shop_id))
            AND c.max_price_yen >= sqlc.arg(min_price) AND (sqlc.arg(max_price)::bigint = 0 OR c.min_price_yen <= sqlc.arg(max_price))
            AND (NOT sqlc.arg(in_stock_only)::boolean OR c.in_stock)
            AND c.gift_services @> coalesce(sqlc.arg(gift_services)::text[], '{}')
        OFFSET 0
    ) AS p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN ratings r ON r.product_id = p.id AND r.review_count > 0
        LEFT JOIN liked_categories lc ON lc.category_id = p.category_id LEFT JOIN liked_shops ls ON ls.shop_id = p.shop_id LEFT JOIN together g ON g.product_id = p.id
        LEFT JOIN other_hits oh ON oh.id = p.id LEFT JOIN name_hits nh ON nh.id = p.id
    WHERE (NOT sqlc.arg(has_long_term)::boolean OR NOT EXISTS (
            SELECT FROM unnest(sqlc.arg(terms)::text[]) WITH ORDINALITY AS t(term, place)
            WHERE length(t.term) > 2 AND strpos(p.name_text, t.term) = 0 AND (t.place = ANY(oh.places)) IS NOT TRUE AND strpos(p.full_text, t.term) = 0))
        AND (sqlc.arg(min_rating)::bigint = 0 OR r.rating_sum * 10 >= sqlc.arg(min_rating) * r.review_count)
), counts AS (
    SELECT category_id, count(*) AS products FROM hits GROUP BY category_id
)
SELECT ARRAY(
        SELECT h.id FROM hits h WHERE NOT sqlc.arg(by_category)::boolean OR h.category_id = ANY(sqlc.arg(category_ids)::text[])
        ORDER BY h.key1 DESC, h.key2 DESC, h.id DESC LIMIT sqlc.arg(max_rows) OFFSET sqlc.arg(skip)
    )::uuid[] AS product_ids,
    ARRAY(SELECT category_id FROM counts ORDER BY category_id)::text[] AS category_ids,
    ARRAY(SELECT products FROM counts ORDER BY category_id)::bigint[] AS category_counts;

-- 言葉に合う商品の数。絞り込みは見ない。max_rows まで数えたら止める。言葉の条件は SearchProducts と揃える。
-- name: CountMatches :one
WITH other_hits AS MATERIALIZED (
    SELECT q.id, array_agg(t.place) AS places
    FROM unnest(sqlc.arg(alternatives)::text[]) WITH ORDINALITY AS t(expr, place) JOIN products q ON q.published AND q.tokens @@ t.expr::tsquery
    WHERE t.expr <> '' GROUP BY q.id
)
SELECT count(*) FROM (
    SELECT FROM (
        SELECT c.* FROM products c
        WHERE c.published AND c.min_price_yen > 0 AND (sqlc.arg(shop_id)::text = '' OR c.shop_id = sqlc.arg(shop_id))
            AND (sqlc.arg(query)::text = '' OR c.tokens @@ sqlc.arg(query)::text::tsquery)
        OFFSET 0
    ) AS p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN other_hits oh ON oh.id = p.id
    WHERE NOT sqlc.arg(has_long_term)::boolean OR NOT EXISTS (
            SELECT FROM unnest(sqlc.arg(terms)::text[]) WITH ORDINALITY AS t(term, place)
            WHERE length(t.term) > 2 AND strpos(p.name_text, t.term) = 0 AND (t.place = ANY(oh.places)) IS NOT TRUE AND strpos(p.full_text, t.term) = 0)
    LIMIT sqlc.arg(max_rows)
) AS matches;

-- 在庫のある商品を先に、一緒に買われた回数の多い順に返し、足りなければ同じカテゴリの人気の順で補う。
-- name: ListRelatedProducts :many
WITH together AS (
    SELECT b.product_id, count(*) AS times
    FROM purchases a JOIN purchases b ON b.order_id = a.order_id AND b.product_id <> a.product_id
    WHERE a.product_id = sqlc.arg(product_id) GROUP BY b.product_id
)
SELECT p.id, p.shop_id, s.name AS shop_name, p.name, p.category_id, p.image_url, p.min_price_yen, p.max_price_yen,
    p.in_stock,
    coalesce(r.review_count, 0)::bigint AS review_count, coalesce(r.rating_sum, 0)::bigint AS rating_sum
FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN ratings r ON r.product_id = p.id LEFT JOIN together g ON g.product_id = p.id
WHERE p.published AND p.min_price_yen > 0 AND p.id <> sqlc.arg(product_id)
    AND (g.times > 0 OR p.category_id = (SELECT c.category_id FROM products c WHERE c.id = sqlc.arg(product_id)))
ORDER BY p.in_stock DESC, coalesce(g.times, 0) DESC, p.popularity DESC, p.id DESC LIMIT sqlc.arg(max_rows);

-- もとの商品と同じカテゴリの商品と、一緒に買われた商品に点を付け、在庫のあるものを点の順に返す。もとの商品は、先にあるものほど重い。
-- 1つのカテゴリばかりにならないよう、カテゴリの中の順位で点を割ってから並べる。
-- name: ListRecommendedProducts :many
WITH seeds AS (
    SELECT p.id, p.category_id, 1.0::float8 / t.place AS weight
    FROM unnest(sqlc.arg(product_ids)::uuid[]) WITH ORDINALITY AS t(id, place) JOIN products p ON p.id = t.id
), interests AS (
    SELECT category_id, sum(weight) AS weight FROM seeds WHERE category_id <> '' GROUP BY category_id
), pairs AS (
    SELECT s.id, s.weight, b.product_id, count(*) AS times
    FROM seeds s JOIN purchases a ON a.product_id = s.id JOIN purchases b ON b.order_id = a.order_id AND b.product_id <> a.product_id
    GROUP BY s.id, s.weight, b.product_id
), together AS (
    SELECT product_id, sum(weight * least(times, 5)) AS weight FROM pairs GROUP BY product_id
), scored AS (
    SELECT p.id, p.category_id, p.popularity, coalesce(i.weight, 0) + coalesce(g.weight, 0) AS score
    FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN interests i ON i.category_id = p.category_id LEFT JOIN together g ON g.product_id = p.id
    WHERE p.published AND p.min_price_yen > 0 AND p.id <> ALL(sqlc.arg(product_ids)::uuid[])
        AND (p.category_id IN (SELECT category_id FROM interests) OR p.id IN (SELECT product_id FROM together))
        AND p.in_stock
), ranked AS (
    SELECT id, score / row_number() OVER (PARTITION BY category_id ORDER BY score DESC, popularity DESC, id DESC) AS score FROM scored
)
SELECT p.id, p.shop_id, s.name AS shop_name, p.name, p.category_id, p.image_url, p.min_price_yen, p.max_price_yen, p.in_stock,
    coalesce(r.review_count, 0)::bigint AS review_count, coalesce(r.rating_sum, 0)::bigint AS rating_sum
FROM ranked k JOIN products p ON p.id = k.id JOIN shops s ON s.shop_id = p.shop_id LEFT JOIN ratings r ON r.product_id = p.id
ORDER BY k.score DESC, p.popularity DESC, p.id DESC LIMIT sqlc.arg(max_rows);

-- 直近90日に売れた商品だけを、売れた数の順に返す。
-- name: ListPopularProducts :many
SELECT p.id, p.shop_id, s.name AS shop_name, p.name, p.category_id, p.image_url, p.min_price_yen, p.max_price_yen, p.in_stock,
    coalesce(r.review_count, 0)::bigint AS review_count, coalesce(r.rating_sum, 0)::bigint AS rating_sum
FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN ratings r ON r.product_id = p.id
WHERE p.published AND p.min_price_yen > 0 AND p.popularity > 0
    AND p.in_stock
ORDER BY p.popularity DESC, p.id DESC LIMIT sqlc.arg(max_rows);

-- 渡した順に返す。
-- name: ListProductsByIDs :many
SELECT p.id, p.shop_id, s.name AS shop_name, p.name, p.category_id, p.image_url, p.min_price_yen, p.max_price_yen,
    p.in_stock,
    coalesce(r.review_count, 0)::bigint AS review_count, coalesce(r.rating_sum, 0)::bigint AS rating_sum
FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN ratings r ON r.product_id = p.id
WHERE p.published AND p.min_price_yen > 0 AND p.id = ANY(sqlc.arg(product_ids)::uuid[])
ORDER BY array_position(sqlc.arg(product_ids)::uuid[], p.id);

-- 読みか文字が、入力の途中の文字で始まる言葉。よく売れている商品にある言葉ほど先に返す。
-- name: ListWordsByPrefix :many
SELECT w.word FROM words w JOIN products p ON p.id = w.product_id JOIN shops s ON s.shop_id = p.shop_id AND s.active
WHERE p.published AND p.min_price_yen > 0
    AND (w.word LIKE sqlc.arg(word_pattern)::text OR sqlc.arg(reading_pattern)::text <> '' AND w.reading LIKE sqlc.arg(reading_pattern)::text)
GROUP BY w.word ORDER BY sum(p.popularity) DESC, count(*) DESC, length(w.word), w.word LIMIT sqlc.arg(max_rows);

-- いま見せられる商品がある店舗。
-- name: ListOpenShops :many
SELECT s.shop_id, s.name FROM shops s WHERE s.active AND EXISTS (SELECT FROM products p WHERE p.shop_id = s.shop_id AND p.published AND p.min_price_yen > 0) ORDER BY s.shop_id;

-- いま見せられる商品があるカテゴリ。上のカテゴリは含めない。
-- name: ListOpenCategories :many
SELECT c.id::text FROM categories c WHERE EXISTS (
    SELECT FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active WHERE p.category_id = c.id::text AND p.published AND p.min_price_yen > 0);

-- サイトマップに載せる商品を page_size 件ずつに分けたときの、それぞれの先頭の商品。
-- name: ListSitemapStarts :many
SELECT t.id FROM (
    SELECT p.id, row_number() OVER (ORDER BY p.id) AS place FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active WHERE p.published AND p.min_price_yen > 0
) AS t WHERE (t.place - 1) % sqlc.arg(page_size)::bigint = 0 ORDER BY t.id;

-- name: ListSitemapProducts :many
SELECT p.id, p.image_url, p.updated_at FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active
WHERE p.published AND p.min_price_yen > 0 AND p.id >= sqlc.arg(first_id) ORDER BY p.id LIMIT sqlc.arg(max_rows);

-- 1日に残す言葉の種類は max_words までにし、でたらめな言葉を送られても増え続けないようにする。
-- name: CountSearchedWord :exec
INSERT INTO searched_words (day, query, searches, misses)
SELECT sqlc.arg(day)::date, sqlc.arg(query)::text, 1, sqlc.arg(misses)::bigint
WHERE (SELECT count(*) FROM searched_words w WHERE w.day = sqlc.arg(day)::date) < sqlc.arg(max_words)::bigint
    OR EXISTS (SELECT FROM searched_words w WHERE w.day = sqlc.arg(day)::date AND w.query = sqlc.arg(query)::text)
ON CONFLICT (day, query) DO UPDATE SET searches = searched_words.searches + 1, misses = searched_words.misses + excluded.misses;

-- name: DeleteOldSearchedWords :exec
DELETE FROM searched_words WHERE day < $1;

-- name: ListSearchedWords :many
SELECT query, sum(searches)::bigint AS searches, sum(misses)::bigint AS misses, max(day)::date AS last_day
FROM searched_words WHERE day >= sqlc.arg(since)::date
GROUP BY query HAVING NOT sqlc.arg(missed_only)::boolean OR sum(misses) > 0
ORDER BY CASE WHEN sqlc.arg(missed_only)::boolean THEN sum(misses) END DESC, sum(searches) DESC, query
LIMIT sqlc.arg(max_rows) OFFSET sqlc.arg(skip);

-- name: ListSynonyms :many
SELECT * FROM synonyms ORDER BY id DESC;

-- 上限を超えて足さないように、足す処理を1つずつ行う。
-- name: LockSynonyms :exec
SELECT pg_advisory_xact_lock(hashtextextended('search.synonyms', 0));

-- name: CountSynonyms :one
SELECT count(*) FROM synonyms;

-- name: AddSynonym :one
INSERT INTO synonyms (id, words, narrower) VALUES ($1, $2, $3) RETURNING *;

-- name: UpdateSynonym :one
UPDATE synonyms SET words = $2, narrower = $3, updated_at = now() WHERE id = $1 RETURNING *;

-- name: DeleteSynonym :one
DELETE FROM synonyms WHERE id = $1 RETURNING *;
