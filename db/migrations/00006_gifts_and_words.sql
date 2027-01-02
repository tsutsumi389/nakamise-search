-- +goose Up
-- 名入れやのしのように、絞り込みに使う、選択肢の種類。選択肢の名前から決める。前からある商品は、起動した後に埋める。
ALTER TABLE products ADD COLUMN gift_services text[] NOT NULL DEFAULT '{}';

-- お客さまが探した言葉の、日本時間の日ごとの回数。だれが探したかと、探した時刻は残さない。
CREATE TABLE searched_words (
    day      date NOT NULL,
    query    text NOT NULL,
    searches bigint NOT NULL,
    -- 商品が1つも見つからなかった回数
    misses   bigint NOT NULL,
    PRIMARY KEY (day, query)
);

-- 運営が足した言い換え。はじめから入っているものは internal/search/synonyms.txt にある。
CREATE TABLE synonyms (
    id         uuid PRIMARY KEY,
    words      text[] NOT NULL,
    narrower   text[] NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE synonyms, searched_words;
ALTER TABLE products DROP COLUMN gift_services;
