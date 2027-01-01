-- +goose Up
-- 入力の途中の文字で始まる言葉を探すための索引。
CREATE INDEX words_reading ON words (reading text_pattern_ops);
CREATE INDEX words_word ON words (word text_pattern_ops);

-- +goose Down
DROP INDEX words_reading, words_word;
