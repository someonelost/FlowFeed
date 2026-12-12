ALTER TABLE comments ADD COLUMN request_id VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NULL,
 ADD UNIQUE KEY uq_comment_author_request (author_id,request_id);
