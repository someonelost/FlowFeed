-- FlowFeed schema. Every *_at, lease_until and minute_ms value is UTC Unix milliseconds.
CREATE TABLE IF NOT EXISTS users (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 username VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 display_name VARCHAR(64) NOT NULL,
 bio VARCHAR(500) NOT NULL DEFAULT '',
 password_hash VARCHAR(255) CHARACTER SET ascii NOT NULL,
 role VARCHAR(16) NOT NULL DEFAULT 'user',
 created_at BIGINT NOT NULL,
 UNIQUE KEY uq_users_username (username)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS sessions (
 token_hash CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
 user_id BIGINT NOT NULL,
 expires_at BIGINT NOT NULL,
 KEY ix_sessions_expiry (expires_at),
 CONSTRAINT fk_sessions_user FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS videos (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 author_id BIGINT NOT NULL,
 title VARCHAR(120) NOT NULL,
 description VARCHAR(2000) NOT NULL DEFAULT '',
 media_path VARCHAR(512) NOT NULL,
 cover_path VARCHAR(512) NOT NULL DEFAULT '',
 status VARCHAR(16) NOT NULL DEFAULT 'published',
 published_at BIGINT NOT NULL,
 created_at BIGINT NOT NULL,
 KEY ix_videos_discover (status, published_at DESC, id DESC),
 KEY ix_videos_author (author_id, status, published_at DESC, id DESC),
 CONSTRAINT fk_videos_author FOREIGN KEY (author_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS follows (
 follower_id BIGINT NOT NULL,
 author_id BIGINT NOT NULL,
 active BOOLEAN NOT NULL,
 updated_at BIGINT NOT NULL,
 PRIMARY KEY (follower_id, author_id),
 KEY ix_follows_fanout (author_id, active, follower_id),
 KEY ix_follows_following (follower_id, active, author_id),
 CONSTRAINT fk_follows_follower FOREIGN KEY (follower_id) REFERENCES users(id),
 CONSTRAINT fk_follows_author FOREIGN KEY (author_id) REFERENCES users(id),
 CONSTRAINT ck_no_self_follow CHECK (follower_id <> author_id)
) ENGINE=InnoDB;

-- Pull promotion is intentionally sticky: old non-fanned posts remain visible
-- after a creator drops below the configurable fanout threshold.
CREATE TABLE IF NOT EXISTS author_delivery (
 author_id BIGINT NOT NULL PRIMARY KEY,
 pull_mode BOOLEAN NOT NULL DEFAULT TRUE,
 CONSTRAINT fk_delivery_author FOREIGN KEY (author_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS reactions (
 user_id BIGINT NOT NULL,
 video_id BIGINT NOT NULL,
 kind VARCHAR(16) CHARACTER SET ascii NOT NULL,
 active BOOLEAN NOT NULL,
 updated_at BIGINT NOT NULL,
 PRIMARY KEY (user_id, video_id, kind),
 KEY ix_reactions_video (video_id, kind, active),
 KEY ix_reactions_favorites (user_id, kind, active, video_id),
 CONSTRAINT fk_reactions_user FOREIGN KEY (user_id) REFERENCES users(id),
 CONSTRAINT fk_reactions_video FOREIGN KEY (video_id) REFERENCES videos(id),
 CONSTRAINT ck_reaction_kind CHECK (kind IN ('like','favorite'))
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS comments (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 video_id BIGINT NOT NULL,
 author_id BIGINT NOT NULL,
 body VARCHAR(1000) NOT NULL,
 deleted BOOLEAN NOT NULL DEFAULT FALSE,
 created_at BIGINT NOT NULL,
 KEY ix_comments_page (video_id, deleted, created_at DESC, id DESC),
 CONSTRAINT fk_comments_video FOREIGN KEY (video_id) REFERENCES videos(id),
 CONSTRAINT fk_comments_author FOREIGN KEY (author_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS video_counts (
 video_id BIGINT NOT NULL PRIMARY KEY,
 likes BIGINT NOT NULL DEFAULT 0,
 favorites BIGINT NOT NULL DEFAULT 0,
 comments BIGINT NOT NULL DEFAULT 0,
 views BIGINT NOT NULL DEFAULT 0,
 CONSTRAINT fk_counts_video FOREIGN KEY (video_id) REFERENCES videos(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS feed_inbox (
 user_id BIGINT NOT NULL,
 video_id BIGINT NOT NULL,
 author_id BIGINT NOT NULL,
 published_at BIGINT NOT NULL,
 PRIMARY KEY (user_id, video_id),
 KEY ix_feed_inbox_page (user_id, published_at DESC, video_id DESC),
 CONSTRAINT fk_inbox_user FOREIGN KEY (user_id) REFERENCES users(id),
 CONSTRAINT fk_inbox_video FOREIGN KEY (video_id) REFERENCES videos(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS notifications (
 id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
 user_id BIGINT NOT NULL,
 actor_id BIGINT NOT NULL,
 video_id BIGINT NOT NULL DEFAULT 0,
 kind VARCHAR(32) NOT NULL,
 is_read BOOLEAN NOT NULL DEFAULT FALSE,
 created_at BIGINT NOT NULL,
 KEY ix_notifications_page (user_id, id DESC),
 CONSTRAINT fk_notifications_user FOREIGN KEY (user_id) REFERENCES users(id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS outbox (
 id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
 target VARCHAR(16) CHARACTER SET ascii NOT NULL,
 event_type VARCHAR(64) CHARACTER SET ascii NOT NULL,
 payload JSON NOT NULL,
 created_at BIGINT NOT NULL,
 next_at BIGINT NOT NULL,
 attempts INT NOT NULL DEFAULT 0,
 lease_owner VARCHAR(96) CHARACTER SET ascii NOT NULL DEFAULT '',
 lease_until BIGINT NOT NULL DEFAULT 0,
 delivered_at BIGINT NULL,
 terminal BOOLEAN NOT NULL DEFAULT FALSE,
 last_error VARCHAR(1000) NOT NULL DEFAULT '',
 KEY ix_outbox_due (terminal, delivered_at, next_at, lease_until)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS consumer_inbox (
 consumer VARCHAR(32) CHARACTER SET ascii NOT NULL,
 event_id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
 processed_at BIGINT NOT NULL,
 PRIMARY KEY (consumer, event_id)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS behavior_requests (
 id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
 payload_hash CHAR(64) CHARACTER SET ascii NOT NULL,
 created_at BIGINT NOT NULL
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS behavior_events (
 event_id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
 video_id BIGINT NOT NULL,
 actor_id BIGINT NOT NULL,
 kind VARCHAR(16) CHARACTER SET ascii NOT NULL,
 duration_ms BIGINT NOT NULL,
 delta BIGINT NOT NULL,
 occurred_at BIGINT NOT NULL,
 received_at BIGINT NOT NULL,
 KEY ix_behavior_video_time (video_id, occurred_at),
 KEY ix_behavior_retention (received_at)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS heat_buckets (
 minute_ms BIGINT NOT NULL,
 video_id BIGINT NOT NULL,
 score DOUBLE NOT NULL DEFAULT 0,
 PRIMARY KEY (minute_ms, video_id),
 KEY ix_heat_video (video_id, minute_ms)
) ENGINE=InnoDB;
