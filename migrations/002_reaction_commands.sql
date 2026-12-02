-- HTTP requests record durable intent; only the worker mutates reaction facts.
CREATE TABLE IF NOT EXISTS reaction_intents (
 user_id BIGINT NOT NULL,
 video_id BIGINT NOT NULL,
 kind VARCHAR(16) CHARACTER SET ascii NOT NULL,
 active BOOLEAN NOT NULL,
 version BIGINT NOT NULL DEFAULT 0,
 command_id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
 PRIMARY KEY (user_id,video_id,kind),
 KEY ix_intent_favorite (user_id,kind,active,video_id),
 CONSTRAINT fk_intent_user FOREIGN KEY (user_id) REFERENCES users(id),
 CONSTRAINT fk_intent_video FOREIGN KEY (video_id) REFERENCES videos(id),
 CONSTRAINT ck_intent_kind CHECK (kind IN ('like','favorite'))
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS reaction_commands (
 id VARCHAR(192) CHARACTER SET ascii COLLATE ascii_bin NOT NULL PRIMARY KEY,
 user_id BIGINT NOT NULL,
 video_id BIGINT NOT NULL,
 kind VARCHAR(16) CHARACTER SET ascii NOT NULL,
 active BOOLEAN NOT NULL,
 version BIGINT NOT NULL,
 status VARCHAR(16) CHARACTER SET ascii NOT NULL,
 intent_changed BOOLEAN NOT NULL,
 requested_at BIGINT NOT NULL,
 completed_at BIGINT NOT NULL DEFAULT 0,
 KEY ix_commands_owner (user_id,requested_at),
 CONSTRAINT ck_command_status CHECK (status IN ('pending','applied','superseded','rejected'))
) ENGINE=InnoDB;
