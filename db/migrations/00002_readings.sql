-- +goose Up
-- まだ名前を受け取っていないSKUは NULL。catalog から取って埋める。
ALTER TABLE skus ADD COLUMN name text;

-- tokens は、full_text に含まれる1文字と2文字の組と、name_tokens を合わせたもの。grams の代わりに索引に使う。
-- name_tokens は、商品、種類、店舗、カテゴリの名前だけの印と読み。小さいので、見つかった商品を1件ずつ確かめるときに使う。
-- text_version は、文を作ったときの決まりの番号。古い番号の商品は、起動した後に作り直す。
ALTER TABLE products ADD COLUMN tokens tsvector NOT NULL DEFAULT '', ADD COLUMN name_tokens tsvector NOT NULL DEFAULT '',
    ADD COLUMN text_version bigint NOT NULL DEFAULT 0;
-- 作り直すまでの間も、入れた言葉そのものでは見つかるようにしておく。
UPDATE products SET tokens = array_to_tsvector(grams);
DROP INDEX products_grams;
ALTER TABLE products DROP COLUMN grams;
CREATE INDEX products_tokens ON products USING gin (tokens) WHERE published;
-- 公開中だけの索引にすると、カテゴリで絞らない問い合わせでも、表を読む代わりに使われることがある。
-- そのとき大きい tokens を1件ずつ読んで遅くなるので、すべての商品の索引にする。
DROP INDEX products_category;
CREATE INDEX products_category ON products (category_id);

-- +goose Down
DROP INDEX products_category;
CREATE INDEX products_category ON products (category_id) WHERE published;
DROP INDEX products_tokens;
ALTER TABLE products ADD COLUMN grams text[] NOT NULL DEFAULT '{}';
UPDATE products SET grams = tsvector_to_array(tokens);
CREATE INDEX products_grams ON products USING gin (grams) WHERE published;
ALTER TABLE products DROP COLUMN tokens, DROP COLUMN name_tokens, DROP COLUMN text_version;
ALTER TABLE skus DROP COLUMN name;
