-- +goose Up
-- 選択肢（のし、名入れなど）と、その中身の名前。まだ受け取っていない商品は NULL。catalog から取って埋める。
ALTER TABLE products ADD COLUMN option_names text[];

-- 商品に出てくる言葉。打ち間違いに近い言葉を探すために使う。
CREATE TABLE words (
    product_id uuid NOT NULL REFERENCES products,
    word       text NOT NULL,
    -- ひらがなの読み
    reading    text NOT NULL,
    PRIMARY KEY (product_id, word)
);

-- +goose Down
DROP TABLE words;
ALTER TABLE products DROP COLUMN option_names;
