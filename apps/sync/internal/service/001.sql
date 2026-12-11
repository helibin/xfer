CREATE TABLE events (
    id INTEGER PRIMARY KEY, source TEXT NOT NULL, ce_source TEXT NOT NULL, ce_id TEXT NOT NULL,
    type TEXT NOT NULL, repository TEXT NOT NULL, reference TEXT NOT NULL, digest TEXT NOT NULL, hash TEXT NOT NULL,
    state TEXT NOT NULL, created_at INTEGER NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '', UNIQUE(source, ce_source, ce_id)
);
CREATE INDEX events_claim ON events(state, next_at, id);
CREATE TABLE source_tags (
    source TEXT NOT NULL, repository TEXT NOT NULL, tag TEXT NOT NULL, digest TEXT NOT NULL,
    generation INTEGER NOT NULL, observed_at INTEGER NOT NULL,
    PRIMARY KEY(source, repository, tag)
);
CREATE TABLE batches (
    id INTEGER PRIMARY KEY, source TEXT NOT NULL, repository TEXT NOT NULL, tag TEXT NOT NULL,
    digest TEXT NOT NULL, generation INTEGER NOT NULL, revision TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'pending', round INTEGER NOT NULL DEFAULT 0,
    recovery_of INTEGER REFERENCES batches(id), created_at INTEGER NOT NULL, finished_at INTEGER,
    UNIQUE(source, repository, tag, generation, revision, round),
    FOREIGN KEY(source, repository, tag) REFERENCES source_tags(source, repository, tag)
);
CREATE TABLE destinations (
    target TEXT NOT NULL, repository TEXT NOT NULL, tag TEXT NOT NULL,
    source TEXT NOT NULL, source_repository TEXT NOT NULL, digest TEXT NOT NULL, generation INTEGER NOT NULL,
    revision TEXT NOT NULL, applied_digest TEXT NOT NULL DEFAULT '', applied_generation INTEGER NOT NULL DEFAULT 0,
    publish_digest TEXT NOT NULL DEFAULT '', unknown_until INTEGER NOT NULL DEFAULT 0,
    cooldown_until INTEGER NOT NULL DEFAULT 0, conflict_revision TEXT NOT NULL DEFAULT '', PRIMARY KEY(target, repository, tag)
);
CREATE TABLE target_tasks (
    id INTEGER PRIMARY KEY, batch_id INTEGER NOT NULL REFERENCES batches(id),
    target TEXT NOT NULL, repository TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'pending',
    attempts INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0, started_at INTEGER,
    deadline_at INTEGER, error TEXT NOT NULL DEFAULT '', UNIQUE(batch_id, target, repository)
);
CREATE INDEX target_tasks_claim ON target_tasks(state, next_at, id);
CREATE TABLE task_channels (
    task_id INTEGER NOT NULL REFERENCES target_tasks(id), channel TEXT NOT NULL, PRIMARY KEY(task_id, channel)
);
CREATE TABLE notifications (
    id INTEGER PRIMARY KEY, batch_id INTEGER NOT NULL REFERENCES batches(id), channel TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'pending', attempts INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0,
    error TEXT NOT NULL DEFAULT '', UNIQUE(batch_id, channel)
);
CREATE INDEX notifications_claim ON notifications(state, next_at, id);
CREATE TABLE reconcile_runs (
    id INTEGER PRIMARY KEY, source TEXT NOT NULL, state TEXT NOT NULL, started_at INTEGER NOT NULL,
    finished_at INTEGER, count INTEGER NOT NULL DEFAULT 0, error TEXT NOT NULL DEFAULT ''
);
