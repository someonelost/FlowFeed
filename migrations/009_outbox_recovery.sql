CREATE TABLE IF NOT EXISTS outbox_recoveries (
 event_id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 recovery_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 target VARCHAR(16) CHARACTER SET ascii NOT NULL,
 reason VARCHAR(500) NOT NULL,
 prior_attempts INT NOT NULL,
 prior_error VARCHAR(1000) NOT NULL,
 recovered_at BIGINT NOT NULL,
 PRIMARY KEY (event_id,recovery_id)
) ENGINE=InnoDB;
