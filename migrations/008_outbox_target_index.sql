-- Match the target equality predicates and next_at/id claim order so LIMIT 1
-- can stop on the ordered index rather than filesorting and locking candidates.
-- lease_until remains a residual eligibility predicate after the ordered keys.
CREATE INDEX ix_outbox_target_due ON outbox (target,terminal,delivered_at,next_at,id,lease_until);
