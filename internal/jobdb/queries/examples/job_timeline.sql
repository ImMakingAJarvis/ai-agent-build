-- job_timeline.sql — every event for one job, oldest first: the
-- detail page's timeline.
--
-- Parameters:
--   $1 text — the job id.
--
-- Columns, in order:
--   seq         bigint  ledger offset
--   at          timestamptz when the event was recorded
--   event       text  event kind
--   from_status text  job status before the event (nullable)
--   to_status   text  job status after the event (nullable)
--   actor       text  who wrote the event
--   detail      jsonb event payload (worker, lane, round, field/from/to)
--
-- Ordered by seq, which is assigned at insert time under the same
-- clock_timestamp as `at` — it is the total order of the ledger and
-- exactly what the index job_events_job (job_id, seq) serves.

SELECT seq, at, event, from_status, to_status, actor, detail
FROM job_events
WHERE job_id = $1
ORDER BY seq;