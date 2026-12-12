CREATE TABLE IF NOT EXISTS behavior_contribution_windows (
 window_start BIGINT NOT NULL,
 actor_id BIGINT NOT NULL,
 video_id BIGINT NOT NULL,
 kind VARCHAR(8) CHARACTER SET ascii NOT NULL,
 PRIMARY KEY (window_start,actor_id,video_id,kind)
) ENGINE=InnoDB;
