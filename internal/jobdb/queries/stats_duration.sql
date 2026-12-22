-- stats_duration.sql — the stats page: run duration and cost shape
-- (p50 / p95) for finished runs inside a time window.
--
-- Parameters:
--   $1 timestamptz — window start over finished_at (inclusive)
--   $2 timestamptz — window end (exclusive)
--
-- Columns, in order:
--   runs            bigint  finished runs in the window
--   p50_duration_ms double precision  median wall time (ms), NULL if none
--   p95_duration_ms double precision  95th-percentile wall time (ms)
--   p50_cost_usd    numeric  median measured cost, NULL if none
--   p95_cost_usd    numeric  95th-percentile measured cost
--   total_cost_usd  numeric  sum of measured cost over the window
--
-- Only runs with a finished_at inside the window count; runs still
-- running, and runs whose duration_ms or cost_usd is NULL, are skipped
-- by percentile_cont (the count and the sum still cover the window).
-- The result is always exactly one row.

SELECT count(*)                                   AS runs,
       percentile_cont(0.5)  WITHIN GROUP (ORDER BY duration_ms)
                                                 AS p50_duration_ms,
       percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms)
                                                 AS p95_duration_ms,
       percentile_cont(0.5)  WITHIN GROUP (ORDER BY cost_usd)
                                                 AS p50_cost_usd,
       percentile_cont(0.95) WITHIN GROUP (ORDER BY cost_usd)
                                                 AS p95_cost_usd,
       coalesce(sum(cost_usd), 0)                AS total_cost_usd
FROM job_runs
WHERE finished_at >= $1
  AND finished_at <  $2;