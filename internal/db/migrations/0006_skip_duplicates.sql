-- キーワード録画で再放送の重複を避ける（同じ回をすでに予約・録画していれば予約しない）
ALTER TABLE keyword_rules ADD COLUMN skip_duplicates INTEGER NOT NULL DEFAULT 1;

-- 同じ回かどうかを番組の概要でも判定するので、予約に概要を残す
-- （番組表の番組は放送後に消えるが、録画済みの予約は残る）
ALTER TABLE reservations ADD COLUMN detail TEXT NOT NULL DEFAULT '';
UPDATE reservations SET detail = COALESCE((
    SELECT p.detail FROM programs p
    WHERE p.network_id = reservations.network_id AND p.service_id = reservations.service_id
      AND p.event_id = reservations.event_id), '');
