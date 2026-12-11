-- Events retain their IDs and retry state; task/batch identities remain provider independent.
CREATE TABLE events_v4 (
    id INTEGER PRIMARY KEY, source TEXT NOT NULL, provider TEXT NOT NULL,
    ce_source TEXT NOT NULL, ce_id TEXT NOT NULL,
    type TEXT NOT NULL, repository TEXT NOT NULL, reference TEXT NOT NULL, digest TEXT NOT NULL, hash TEXT NOT NULL,
    state TEXT NOT NULL, created_at INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '', UNIQUE(source, provider, ce_source, ce_id)
);
INSERT INTO events_v4 SELECT id,source,
    CASE WHEN type IN ('PUSH_ARTIFACT','harbor.artifact.pushed') THEN 'harbor' ELSE 'zot' END,
    ce_source,ce_id,type,repository,reference,digest,hash,state,created_at,attempts,next_at,error FROM events;
DROP TABLE events;
ALTER TABLE events_v4 RENAME TO events;
CREATE INDEX events_claim ON events(state, next_at, id);
