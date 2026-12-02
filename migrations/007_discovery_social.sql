CREATE TABLE IF NOT EXISTS direct_messages (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 sender_id BIGINT NOT NULL,
 recipient_id BIGINT NOT NULL,
 request_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 body TEXT NOT NULL,
 is_read BOOLEAN NOT NULL DEFAULT FALSE,
 created_at BIGINT NOT NULL,
 UNIQUE KEY ux_message_request (sender_id,request_id),
 KEY ix_message_sender_peer (sender_id,recipient_id,id DESC),
 KEY ix_message_recipient_peer (recipient_id,sender_id,id DESC),
 KEY ix_message_unread (recipient_id,is_read,id),
 CONSTRAINT fk_message_sender FOREIGN KEY (sender_id) REFERENCES users(id),
 CONSTRAINT fk_message_recipient FOREIGN KEY (recipient_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS realtime_heads (
 user_id BIGINT NOT NULL PRIMARY KEY,
 last_id BIGINT NOT NULL DEFAULT 0,
 CONSTRAINT fk_realtime_head_user FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS realtime_events (
 id BIGINT NOT NULL,
 user_id BIGINT NOT NULL,
 kind VARCHAR(24) CHARACTER SET ascii NOT NULL,
 source_id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 created_at BIGINT NOT NULL,
 PRIMARY KEY (user_id,id),
 UNIQUE KEY ux_realtime_source (user_id,kind,source_id),
 KEY ix_realtime_retention (created_at),
 CONSTRAINT fk_realtime_user FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB;
