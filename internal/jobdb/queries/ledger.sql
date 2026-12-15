-- ledger.sql — the dashboard's recent-activity panel.
--
-- Parameters:
--   $1 int — how many events to return (the LIMIT).
--
-- Columns, in order:
--   seq         bigint  the ledger offset (job_events PK)
--   at          timestamptz when the event was recorded
--   job_id      text  the job the event belongs to
--   event       text  event kind (ingested, claimed, finished, ...)
--   from_status text  job status before the event (nullable)
--   to_status   text  job status after the event (nullable)
--   actor       text  who wrote the event
--   title       text  job title (nullable — job_events has no FK, the
--                     ledger outlives a purged job)
--   job_status  text  the job's current status (nullable)
--   pool        text  the job's pool (nullable)
--
-- Newest first: seq is a bigserial, so ORDER BY seq DESC is the ledger
-- order and uses job_events_at / the PK.

SELECT e.seq,
       e.at,
       e.job_id,
       e.event,
       e.from_status,
       e.to_status,
       e.actor,
       j.title,
       j.status AS job_status,
       j.pool
FROM job_events e
LEFT JOIN jobs j ON j.id = e.job_id
ORDER BY e.seq DESC
LIMIT $1;