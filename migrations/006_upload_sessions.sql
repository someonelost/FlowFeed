CREATE TABLE IF NOT EXISTS media_budget (
 singleton TINYINT NOT NULL PRIMARY KEY,
 used_bytes BIGINT NOT NULL DEFAULT 0,
 object_count BIGINT NOT NULL DEFAULT 0
) ENGINE=InnoDB;
INSERT IGNORE INTO media_budget (singleton) VALUES (1);

CREATE TABLE IF NOT EXISTS media_usage (
 user_id BIGINT NOT NULL PRIMARY KEY,
 used_bytes BIGINT NOT NULL DEFAULT 0,
 object_count BIGINT NOT NULL DEFAULT 0,
 CONSTRAINT fk_media_usage_user FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS media_assets (
 path VARCHAR(512) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
 user_id BIGINT NOT NULL,
 size BIGINT NOT NULL,
 created_at BIGINT NOT NULL,
 protected BOOLEAN NOT NULL DEFAULT FALSE,
 released_at BIGINT NOT NULL DEFAULT 0,
 KEY ix_media_gc (protected,released_at,created_at),
 CONSTRAINT fk_media_asset_user FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS upload_sessions (
 id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
 user_id BIGINT NOT NULL,
 filename VARCHAR(255) NOT NULL,
 kind VARCHAR(8) CHARACTER SET ascii NOT NULL,
 mime VARCHAR(32) CHARACTER SET ascii NOT NULL,
 size BIGINT NOT NULL,
 sha256 CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 chunk_size BIGINT NOT NULL,
 part_count INT NOT NULL,
 status VARCHAR(16) CHARACTER SET ascii NOT NULL,
 media_path VARCHAR(512) NOT NULL DEFAULT '',
 created_at BIGINT NOT NULL,
 expires_at BIGINT NOT NULL,
 KEY ix_upload_owner (user_id,created_at DESC,id),
 KEY ix_upload_expiry (status,expires_at),
 KEY ix_upload_fingerprint (user_id,sha256,kind,size),
 CONSTRAINT fk_upload_user FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS upload_parts (
 upload_id CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 part_number INT NOT NULL,
 size BIGINT NOT NULL,
 sha256 CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 PRIMARY KEY (upload_id,part_number),
 CONSTRAINT fk_upload_part_session FOREIGN KEY (upload_id) REFERENCES upload_sessions(id)
) ENGINE=InnoDB;
