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
INSERT INTO products (id, shop_id, revision, published, name, description, category_id, image_url, min_price_yen, max_price_yen, option_names)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, sqlc.arg(option_names)::text[])
ON CONFLICT (id) DO UPDATE SET revision = excluded.revision, published = excluded.published, name = excluded.name, description = excluded.description,
    category_id = excluded.category_id, image_url = excluded.image_url, min_price_yen = excluded.min_price_yen, max_price_yen = excluded.max_price_yen,
    option_names = excluded.option_names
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
UPDATE products SET name_text = $2, full_text = $3, tokens = array_to_tsvector(sqlc.arg(tokens)::text[]),
    name_tokens = array_to_tsvector(sqlc.arg(name_tokens)::text[]), text_version = $4 WHERE id = $1;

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

-- query で索引を引く。2文字までの言葉は、それだけで正しく探せる。
-- 3文字以上の言葉（has_long_term）は、離れた場所にある文字の組にも当たるので、terms の文字そのものか、同じ順番の names（名前の読みと言い換え）か
-- others（説明も含めた言い換え）があることを、読むのが軽い順に確かめる。
-- 式は、1件ごとに読み直さないように、配列ごと tsquery にする。
-- 探す言葉がないときは、tokens と full_text を読まずに済ませる。どちらも大きく、読むだけで時間がかかる。
-- 並べ方は、どれも最後に新しい順で揃える。
-- liked（見た商品など）があれば、近さを 0 から 1 で付ける。先にあるものほど重い。
--   同じカテゴリで値段も近い: 0.5、一緒に買われている（5回で頭打ち）: 0.3、同じ店舗: 0.2
-- 近さは売れた数と合わせて使い、近さ 1 は、売れた数の約20倍（e の3乗）にあたる。よく売れている商品を、少し近いだけの商品が追い越さない。
-- name: SearchProducts :many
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
)
SELECT p.id, p.shop_id, s.name AS shop_name, p.name, p.category_id, p.image_url, p.min_price_yen, p.max_price_yen,
    EXISTS (SELECT FROM skus k JOIN stocks t ON t.sku_id = k.id WHERE k.product_id = p.id AND k.active AND t.available > 0) AS in_stock,
    coalesce(r.review_count, 0)::bigint AS review_count, coalesce(r.rating_sum, 0)::bigint AS rating_sum
FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN ratings r ON r.product_id = p.id AND r.review_count > 0
    LEFT JOIN liked_categories lc ON lc.category_id = p.category_id LEFT JOIN liked_shops ls ON ls.shop_id = p.shop_id LEFT JOIN together g ON g.product_id = p.id
WHERE p.published AND p.min_price_yen > 0
    AND (sqlc.arg(query)::text = '' OR p.tokens @@ sqlc.arg(query)::text::tsquery)
    AND (NOT sqlc.arg(has_long_term)::boolean OR NOT EXISTS (
        SELECT FROM generate_subscripts(sqlc.arg(terms)::text[], 1) AS i
        WHERE length((sqlc.arg(terms)::text[])[i]) > 2 AND strpos(p.name_text, (sqlc.arg(terms)::text[])[i]) = 0
            AND NOT p.name_tokens @@ (sqlc.arg(names)::text[]::tsquery[])[i] AND strpos(p.full_text, (sqlc.arg(terms)::text[])[i]) = 0
            AND NOT ((sqlc.arg(others)::text[])[i] <> '' AND p.tokens @@ (sqlc.arg(others)::text[]::tsquery[])[i])))
    AND (NOT sqlc.arg(by_category)::boolean OR p.category_id = ANY(sqlc.arg(category_ids)::text[]))
    AND (sqlc.arg(shop_id)::text = '' OR p.shop_id = sqlc.arg(shop_id))
    AND p.max_price_yen >= sqlc.arg(min_price) AND (sqlc.arg(max_price)::bigint = 0 OR p.min_price_yen <= sqlc.arg(max_price))
    AND (sqlc.arg(min_rating)::bigint = 0 OR r.rating_sum * 10 >= sqlc.arg(min_rating) * r.review_count)
    AND (NOT sqlc.arg(in_stock_only)::boolean OR EXISTS (SELECT FROM skus k JOIN stocks t ON t.sku_id = k.id WHERE k.product_id = p.id AND k.active AND t.available > 0))
ORDER BY
    -- 商品名に、入れた言葉そのものがある商品、読みか言い換えがある商品、ほかの商品の順にする。
    CASE WHEN sqlc.arg(sort)::text = 'relevance' THEN (
        SELECT sum(CASE WHEN strpos(p.name_text, (sqlc.arg(terms)::text[])[i]) > 0 THEN 2 WHEN p.name_tokens @@ (sqlc.arg(product_names)::text[]::tsquery[])[i] THEN 1 ELSE 0 END)
        FROM generate_subscripts(sqlc.arg(terms)::text[], 1) AS i) END DESC,
    CASE WHEN sqlc.arg(sort) = 'price_asc' THEN p.min_price_yen END,
    CASE WHEN sqlc.arg(sort) = 'price_desc' THEN p.min_price_yen END DESC,
    CASE WHEN sqlc.arg(sort) = 'rating' THEN coalesce(r.rating_sum::float8 / r.review_count, 0) END DESC,
    CASE WHEN sqlc.arg(sort) = 'rating' THEN coalesce(r.review_count, 0) END DESC,
    CASE WHEN sqlc.arg(sort) = 'relevance' THEN ln(1 + p.popularity::float8) + 3 * (
        coalesce(0.5 * lc.weight * exp(-abs(ln(p.min_price_yen::float8) - lc.price)), 0) + coalesce(0.3 * g.weight, 0) + coalesce(0.2 * ls.weight, 0)) END DESC,
    CASE WHEN sqlc.arg(sort) = 'popular' THEN p.popularity END DESC,
    p.id DESC
LIMIT sqlc.arg(max_rows) OFFSET sqlc.arg(skip);

-- カテゴリで絞る前の件数。ほかの条件は SearchProducts と揃える。
-- name: CountByCategory :many
SELECT p.category_id, count(*) AS products
FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN ratings r ON r.product_id = p.id AND r.review_count > 0
WHERE p.published AND p.min_price_yen > 0
    AND (sqlc.arg(query)::text = '' OR p.tokens @@ sqlc.arg(query)::text::tsquery)
    AND (NOT sqlc.arg(has_long_term)::boolean OR NOT EXISTS (
        SELECT FROM generate_subscripts(sqlc.arg(terms)::text[], 1) AS i
        WHERE length((sqlc.arg(terms)::text[])[i]) > 2 AND strpos(p.name_text, (sqlc.arg(terms)::text[])[i]) = 0
            AND NOT p.name_tokens @@ (sqlc.arg(names)::text[]::tsquery[])[i] AND strpos(p.full_text, (sqlc.arg(terms)::text[])[i]) = 0
            AND NOT ((sqlc.arg(others)::text[])[i] <> '' AND p.tokens @@ (sqlc.arg(others)::text[]::tsquery[])[i])))
    AND (sqlc.arg(shop_id)::text = '' OR p.shop_id = sqlc.arg(shop_id))
    AND p.max_price_yen >= sqlc.arg(min_price) AND (sqlc.arg(max_price)::bigint = 0 OR p.min_price_yen <= sqlc.arg(max_price))
    AND (sqlc.arg(min_rating)::bigint = 0 OR r.rating_sum * 10 >= sqlc.arg(min_rating) * r.review_count)
    AND (NOT sqlc.arg(in_stock_only)::boolean OR EXISTS (SELECT FROM skus k JOIN stocks t ON t.sku_id = k.id WHERE k.product_id = p.id AND k.active AND t.available > 0))
GROUP BY p.category_id ORDER BY p.category_id;

-- 言葉に合う商品の数。絞り込みは見ない。max_rows まで数えたら止める。言葉の条件は SearchProducts と揃える。
-- name: CountMatches :one
SELECT count(*) FROM (
    SELECT FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active
    WHERE p.published AND p.min_price_yen > 0 AND (sqlc.arg(shop_id)::text = '' OR p.shop_id = sqlc.arg(shop_id))
        AND (sqlc.arg(query)::text = '' OR p.tokens @@ sqlc.arg(query)::text::tsquery)
        AND (NOT sqlc.arg(has_long_term)::boolean OR NOT EXISTS (
            SELECT FROM generate_subscripts(sqlc.arg(terms)::text[], 1) AS i
            WHERE length((sqlc.arg(terms)::text[])[i]) > 2 AND strpos(p.name_text, (sqlc.arg(terms)::text[])[i]) = 0
                AND NOT p.name_tokens @@ (sqlc.arg(names)::text[]::tsquery[])[i] AND strpos(p.full_text, (sqlc.arg(terms)::text[])[i]) = 0
                AND NOT ((sqlc.arg(others)::text[])[i] <> '' AND p.tokens @@ (sqlc.arg(others)::text[]::tsquery[])[i])))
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
    EXISTS (SELECT FROM skus k JOIN stocks t ON t.sku_id = k.id WHERE k.product_id = p.id AND k.active AND t.available > 0) AS in_stock,
    coalesce(r.review_count, 0)::bigint AS review_count, coalesce(r.rating_sum, 0)::bigint AS rating_sum
FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN ratings r ON r.product_id = p.id LEFT JOIN together g ON g.product_id = p.id
WHERE p.published AND p.min_price_yen > 0 AND p.id <> sqlc.arg(product_id)
    AND (g.times > 0 OR p.category_id = (SELECT c.category_id FROM products c WHERE c.id = sqlc.arg(product_id)))
ORDER BY in_stock DESC, coalesce(g.times, 0) DESC, p.popularity DESC, p.id DESC LIMIT sqlc.arg(max_rows);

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
        AND EXISTS (SELECT FROM skus k JOIN stocks t ON t.sku_id = k.id WHERE k.product_id = p.id AND k.active AND t.available > 0)
), ranked AS (
    SELECT id, score / row_number() OVER (PARTITION BY category_id ORDER BY score DESC, popularity DESC, id DESC) AS score FROM scored
)
SELECT p.id, p.shop_id, s.name AS shop_name, p.name, p.category_id, p.image_url, p.min_price_yen, p.max_price_yen, true AS in_stock,
    coalesce(r.review_count, 0)::bigint AS review_count, coalesce(r.rating_sum, 0)::bigint AS rating_sum
FROM ranked k JOIN products p ON p.id = k.id JOIN shops s ON s.shop_id = p.shop_id LEFT JOIN ratings r ON r.product_id = p.id
ORDER BY k.score DESC, p.popularity DESC, p.id DESC LIMIT sqlc.arg(max_rows);

-- 直近90日に売れた商品だけを、売れた数の順に返す。
-- name: ListPopularProducts :many
SELECT p.id, p.shop_id, s.name AS shop_name, p.name, p.category_id, p.image_url, p.min_price_yen, p.max_price_yen, true AS in_stock,
    coalesce(r.review_count, 0)::bigint AS review_count, coalesce(r.rating_sum, 0)::bigint AS rating_sum
FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active LEFT JOIN ratings r ON r.product_id = p.id
WHERE p.published AND p.min_price_yen > 0 AND p.popularity > 0
    AND EXISTS (SELECT FROM skus k JOIN stocks t ON t.sku_id = k.id WHERE k.product_id = p.id AND k.active AND t.available > 0)
ORDER BY p.popularity DESC, p.id DESC LIMIT sqlc.arg(max_rows);

-- 渡した順に返す。
-- name: ListProductsByIDs :many
SELECT p.id, p.shop_id, s.name AS shop_name, p.name, p.category_id, p.image_url, p.min_price_yen, p.max_price_yen,
    EXISTS (SELECT FROM skus k JOIN stocks t ON t.sku_id = k.id WHERE k.product_id = p.id AND k.active AND t.available > 0) AS in_stock,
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
SELECT DISTINCT p.category_id FROM products p JOIN shops s ON s.shop_id = p.shop_id AND s.active WHERE p.published AND p.min_price_yen > 0 AND p.category_id <> '';
