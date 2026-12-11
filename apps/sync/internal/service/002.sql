CREATE TABLE channel_failures (
    channel TEXT NOT NULL, task_id INTEGER NOT NULL REFERENCES target_tasks(id),
    recovered_by INTEGER REFERENCES batches(id), PRIMARY KEY(channel, task_id)
);
CREATE INDEX channel_failures_recovered ON channel_failures(recovered_by, channel);
INSERT INTO channel_failures(channel,task_id)
SELECT c.channel,t.id FROM target_tasks t JOIN task_channels c ON c.task_id=t.id
JOIN batches b ON b.id=t.batch_id
WHERE t.state='failed' AND b.finished_at IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM batches r JOIN notifications n ON n.batch_id=r.id
    WHERE r.recovery_of=b.id AND n.channel=c.channel AND n.state='sent' AND r.state='succeeded'
);
