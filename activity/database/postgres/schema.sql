CREATE TABLE nvl_activity_entries (
    id            uuid PRIMARY KEY,
    event         text NOT NULL,
    subject_type  text,
    subject_id    text,
    actor_type    text NOT NULL,
    actor_id      text NOT NULL,
    changes       jsonb NOT NULL DEFAULT '{}',
    context       jsonb NOT NULL DEFAULT '{}',
    batch_id      uuid,
    occurred_at   timestamptz(6) NOT NULL,
    recorded_at   timestamptz(6) NOT NULL,
    CHECK ((subject_type IS NULL) = (subject_id IS NULL))
);
CREATE INDEX nvl_activity_subject ON nvl_activity_entries (subject_type, subject_id, occurred_at, id);
CREATE INDEX nvl_activity_actor ON nvl_activity_entries (actor_type, actor_id, occurred_at, id);
CREATE INDEX nvl_activity_newest ON nvl_activity_entries (occurred_at, id);
CREATE INDEX nvl_activity_expiry ON nvl_activity_entries (event, recorded_at);
CREATE INDEX nvl_activity_batch ON nvl_activity_entries (batch_id) WHERE batch_id IS NOT NULL;
