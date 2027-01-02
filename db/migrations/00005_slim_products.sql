-- +goose Up
-- 検索では、多くの商品を一度に読む。そのときに読む量を減らす。
--
-- 表を書き直すので、大きい索引は先に消し、最後に作る。あるままだと何倍も時間がかかる。
DROP INDEX products_tokens;
-- in_stock は、買えるSKUが1つでもあるか。探すたびに skus と stocks を調べないように、在庫か商品が変わったときに写す。
ALTER TABLE products ADD COLUMN in_stock boolean NOT NULL DEFAULT false;
UPDATE products p SET in_stock = true WHERE EXISTS (SELECT FROM skus k JOIN stocks t ON t.sku_id = k.id WHERE k.product_id = p.id AND k.active AND t.available > 0);
-- name_tokens と同じ印は tokens にもあり、索引から探せるので要らない。
ALTER TABLE products DROP COLUMN name_tokens;
-- 説明のような、探すときに使わない大きい列は、別の場所に分けて置く。探すときに1件ずつ確かめる列は、分けない。
ALTER TABLE products SET (toast_tuple_target = 256);
ALTER TABLE products ALTER COLUMN name_text SET STORAGE MAIN, ALTER COLUMN full_text SET STORAGE MAIN,
    ALTER COLUMN shop_id SET STORAGE MAIN, ALTER COLUMN category_id SET STORAGE MAIN;
-- 置き方の変更は、新しく書く行にしか効かないので、型の指定で表を書き直す。
ALTER TABLE products ALTER COLUMN description TYPE text USING description || '';
CREATE INDEX products_tokens ON products USING gin (tokens) WHERE published;

-- +goose Down
ALTER TABLE products ALTER COLUMN name_text SET STORAGE EXTENDED, ALTER COLUMN full_text SET STORAGE EXTENDED,
    ALTER COLUMN shop_id SET STORAGE EXTENDED, ALTER COLUMN category_id SET STORAGE EXTENDED;
ALTER TABLE products RESET (toast_tuple_target);
ALTER TABLE products ADD COLUMN name_tokens tsvector NOT NULL DEFAULT '', DROP COLUMN in_stock;
-- name_tokens は、起動した後に作り直す。
UPDATE products SET text_version = 0;
