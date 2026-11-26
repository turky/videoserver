CREATE TABLE channels (
    id                  INTEGER PRIMARY KEY,
    type                TEXT    NOT NULL,          -- GR / BS / CS
    channel             TEXT    NOT NULL,          -- recpt1 channel ("27", "BS15_0")
    network_id          INTEGER NOT NULL,
    transport_stream_id INTEGER NOT NULL,
    service_id          INTEGER NOT NULL,
    name                TEXT    NOT NULL,
    enabled             INTEGER NOT NULL DEFAULT 1,
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL,
    UNIQUE (network_id, service_id)
);

CREATE TABLE programs (
    network_id  INTEGER NOT NULL,
    service_id  INTEGER NOT NULL,
    event_id    INTEGER NOT NULL,
    start_at    INTEGER NOT NULL,                  -- unix seconds
    end_at      INTEGER NOT NULL,                  -- unix seconds
    title       TEXT    NOT NULL,
    detail      TEXT    NOT NULL DEFAULT '',
    extended    TEXT    NOT NULL DEFAULT '[]',     -- JSON [{"description","item"}]
    genre       TEXT    NOT NULL DEFAULT '',       -- 最初のジャンル大分類（表示の色分け用）
    categories  TEXT    NOT NULL DEFAULT '[]',     -- JSON
    video       TEXT    NOT NULL DEFAULT '',       -- "HD 16:9"
    free_ca     INTEGER NOT NULL DEFAULT 0,
    updated_at  INTEGER NOT NULL,                  -- 最後にEPGで見えた時刻
    PRIMARY KEY (network_id, service_id, event_id)
) WITHOUT ROWID;

CREATE INDEX programs_service_start ON programs (network_id, service_id, start_at);
CREATE INDEX programs_start ON programs (start_at);

CREATE TABLE epg_jobs (
    id          INTEGER PRIMARY KEY,
    started_at  INTEGER NOT NULL,
    ended_at    INTEGER,
    status      TEXT    NOT NULL,                  -- running / done / failed
    detail      TEXT    NOT NULL DEFAULT ''
);
