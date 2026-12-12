ALTER TABLE upload_sessions ADD COLUMN cleanup_retry_at BIGINT NOT NULL DEFAULT 0;
ALTER TABLE media_assets ADD COLUMN cleanup_retry_at BIGINT NOT NULL DEFAULT 0;
