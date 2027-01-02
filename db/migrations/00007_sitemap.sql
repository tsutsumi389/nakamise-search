-- +goose Up
-- 検索エンジンに伝える、商品の内容か、買えるかどうかが変わった時刻。前からある商品は分からないので NULL。
ALTER TABLE products ADD COLUMN updated_at timestamptz;

-- +goose Down
ALTER TABLE products DROP COLUMN updated_at;
