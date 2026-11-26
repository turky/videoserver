-- 番組表での並び順（0 = 未設定。未設定の局は設定済みの局の後ろに物理ch順で並ぶ）
ALTER TABLE channels ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
