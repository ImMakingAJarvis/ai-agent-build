-- stats_by_state.sql — the stats page: how many jobs sit in each
-- status, for jobs created inside a time window.
--
-- Parameters:
--   $1 timestamptz — window start (inclusive)
--   $2 timestamptz — window end (exclusive)
--
-- Columns, in order:
--   status text  the job's current status (ready, running, done, ...)
--   jobs   bigint how many jobs are in that status
--
-- One row per status that has at least one job; statuses with none are
-- absent (the dashboard renders the known set itself). Jobs with a NULL
-- created_at (bad or missing timestamp) fall outside any window and are
-- not counted.

SELECT j.status AS status,
       count(*) AS jobs
FROM jobs j
WHERE j.created_at >= $1
  AND j.created_at <  $2
GROUP BY j.status
ORDER BY jobs DESC, status;