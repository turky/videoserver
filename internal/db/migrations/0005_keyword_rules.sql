-- キーワード録画: 条件に合う番組を、番組表の取得のたびに自動で予約する
CREATE TABLE keyword_rules (
    id          INTEGER PRIMARY KEY,
    name        TEXT    NOT NULL,
    keyword     TEXT    NOT NULL DEFAULT '',       -- 検索と同じ書式（スペースで AND、-語 で除外、"..."）
    tags        TEXT    NOT NULL DEFAULT '',       -- タイトルの記号（"字,再"）。すべてを持つ番組だけ
    genre       TEXT    NOT NULL DEFAULT '',       -- ジャンル大分類
    type        TEXT    NOT NULL DEFAULT '',       -- '' = すべて / GR / BS
    extended    INTEGER NOT NULL DEFAULT 0,        -- 番組詳細（出演者など）も検索する
    enabled     INTEGER NOT NULL DEFAULT 1,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

-- 予約を作ったキーワード録画（NULL = 手動の予約）
ALTER TABLE reservations ADD COLUMN rule_id INTEGER REFERENCES keyword_rules (id) ON DELETE SET NULL;
CREATE INDEX reservations_rule ON reservations (rule_id);
