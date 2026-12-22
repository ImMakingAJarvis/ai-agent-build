-- stats_by_pool.sql — the stats page: how many jobs belong to each
-- pool, for jobs created inside a time window.
--
-- Parameters:
--   $1 timestamptz — window start (inclusive)
--   $2 timestamptz — window end (exclusive)
--
-- Columns, in order:
--   pool text  the job's pool (PoolFor(spec))
--   jobs bigint how many jobs are in that pool
--
-- One row per pool that has at least one job. Same created_at window
-- rule as stats_by_state.sql.

SELECT j.pool AS pool,
       count(*) AS jobs
FROM jobs j
WHERE j.created_at >= $1
  AND j.created_at <  $2
GROUP BY j.pool
ORDER BY jobs DESC, pool;