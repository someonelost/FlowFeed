-- Version and bucket changes commit atomically. Existing buckets are recovered
-- by a consistent snapshot before the Redis projection can be marked ready.
CREATE TABLE IF NOT EXISTS heat_projection (
 singleton TINYINT NOT NULL PRIMARY KEY,
 version BIGINT NOT NULL DEFAULT 0,
 CONSTRAINT ck_heat_singleton CHECK (singleton=1),
 CONSTRAINT ck_heat_version CHECK (version>=0)
) ENGINE=InnoDB;
INSERT IGNORE INTO heat_projection (singleton,version) VALUES (1,0);
