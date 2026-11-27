-- MP4 へのエンコード（録画1件につき1つ）
--   encode_status: '' = 未エンコード / queued / running / done / failed / cancelled
ALTER TABLE recordings ADD COLUMN encode_status TEXT    NOT NULL DEFAULT '';
ALTER TABLE recordings ADD COLUMN encode_path   TEXT    NOT NULL DEFAULT '';
ALTER TABLE recordings ADD COLUMN encode_size   INTEGER NOT NULL DEFAULT 0;
ALTER TABLE recordings ADD COLUMN encode_error  TEXT    NOT NULL DEFAULT '';
ALTER TABLE recordings ADD COLUMN encoded_at    INTEGER;
