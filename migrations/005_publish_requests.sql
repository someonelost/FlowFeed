-- Receipts share the publication transaction, so an empty receipt never commits.
CREATE TABLE IF NOT EXISTS publish_requests (
 user_id BIGINT NOT NULL,
 request_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 payload_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 video_id BIGINT NULL,
 created_at BIGINT NOT NULL,
 PRIMARY KEY (user_id,request_id),
 CONSTRAINT fk_publish_request_user FOREIGN KEY (user_id) REFERENCES users(id),
 CONSTRAINT fk_publish_request_video FOREIGN KEY (video_id) REFERENCES videos(id)
) ENGINE=InnoDB;
