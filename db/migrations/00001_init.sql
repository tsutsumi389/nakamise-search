-- +goose Up
CREATE TABLE shops (
    shop_id       text PRIMARY KEY,
    name          text NOT NULL DEFAULT '',
    name_revision bigint NOT NULL DEFAULT -1,
    active        boolean NOT NULL DEFAULT false,
    revision      bigint NOT NULL DEFAULT -1
);

-- catalog から写したカテゴリ
CREATE TABLE categories (
    id        uuid PRIMARY KEY,
    name      text NOT NULL,
    -- 最上位なら空
    parent_id text NOT NULL
);

CREATE TABLE products (
    id            uuid PRIMARY KEY,
    shop_id       text NOT NULL,
    revision      bigint NOT NULL,
    published     boolean NOT NULL,
    name          text NOT NULL,
    description   text NOT NULL,
    category_id   text NOT NULL,
    image_url     text NOT NULL,
    -- 販売中のSKUがなければ 0
    min_price_yen bigint NOT NULL,
    max_price_yen bigint NOT NULL,
    -- 直近90日に売れた数
    popularity    bigint NOT NULL DEFAULT 0,
    -- 探すために表記を揃えた商品名と、店舗名やカテゴリ名も合わせた全文
    name_text     text NOT NULL DEFAULT '',
    full_text     text NOT NULL DEFAULT '',
    -- full_text に含まれる1文字と2文字の組
    grams         text[] NOT NULL DEFAULT '{}'
);
CREATE INDEX products_grams ON products USING gin (grams) WHERE published;
CREATE INDEX products_shop ON products (shop_id);
CREATE INDEX products_category ON products (category_id) WHERE published;

CREATE TABLE skus (
    id         uuid PRIMARY KEY,
    product_id uuid NOT NULL REFERENCES products,
    active     boolean NOT NULL
);
CREATE INDEX skus_product ON skus (product_id) WHERE active;

-- 商品より先に届くことがあるので、SKUとは分けて持つ
CREATE TABLE stocks (
    sku_id    uuid PRIMARY KEY,
    available bigint NOT NULL,
    revision  bigint NOT NULL
);

CREATE TABLE ratings (
    product_id   uuid PRIMARY KEY,
    revision     bigint NOT NULL,
    review_count bigint NOT NULL,
    rating_sum   bigint NOT NULL
);

-- どの商品が一緒に買われたか。買った人は残さない
CREATE TABLE purchases (
    order_id   uuid NOT NULL,
    product_id uuid NOT NULL,
    units      bigint NOT NULL,
    bought_at  timestamptz NOT NULL,
    PRIMARY KEY (order_id, product_id)
);
CREATE INDEX purchases_product ON purchases (product_id, bought_at);
CREATE INDEX purchases_old ON purchases (bought_at);

-- +goose Down
DROP TABLE purchases, ratings, stocks, skus, products, categories, shops;
