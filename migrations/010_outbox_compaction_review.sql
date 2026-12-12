ALTER TABLE outbox ADD COLUMN compaction_state TINYINT UNSIGNED NOT NULL DEFAULT 0, ADD INDEX ix_outbox_compaction (compaction_state,terminal,delivered_at,id);
