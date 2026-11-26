CREATE TABLE reservations (
    id          INTEGER PRIMARY KEY,
    type        TEXT    NOT NULL,                  -- GR / BS / CS（チューナー重複の判定用）
    network_id  INTEGER NOT NULL,
    service_id  INTEGER NOT NULL,
    event_id    INTEGER NOT NULL,
    title       TEXT    NOT NULL,
    start_at    INTEGER NOT NULL,                  -- 番組の開始（EPGの更新で追従する）
    end_at      INTEGER NOT NULL,
    status      TEXT    NOT NULL,                  -- scheduled / recording / done / failed / cancelled
    note        TEXT    NOT NULL DEFAULT '',       -- 失敗理由など
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL
);

-- 同じ番組を二重に予約しない（終わった予約は残してよい）
CREATE UNIQUE INDEX reservations_active_event ON reservations (network_id, service_id, event_id)
    WHERE status IN ('scheduled', 'recording');
CREATE INDEX reservations_status_start ON reservations (status, start_at);

CREATE TABLE recordings (
    id              INTEGER PRIMARY KEY,
    reservation_id  INTEGER NOT NULL REFERENCES reservations (id),
    path            TEXT    NOT NULL,
    device          TEXT    NOT NULL,
    started_at      INTEGER NOT NULL,
    ended_at        INTEGER,
    size            INTEGER NOT NULL DEFAULT 0,
    status          TEXT    NOT NULL,              -- recording / done / failed / cancelled
    error           TEXT    NOT NULL DEFAULT ''
);

CREATE INDEX recordings_reservation ON recordings (reservation_id);
