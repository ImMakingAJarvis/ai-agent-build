-- history.sql — every attempt at one job: the detail page's run
-- history (attempt numbering, outcome, duration, cost).
--
-- Parameters:
--   $1 text — the job id.
--
-- Columns, in order:
--   run_id         bigint  job_runs PK
--   job_id         text  the job
--   attempt        int  1, 2, 3 ... per job (job_runs UNIQUE(job_id, attempt))
--   worker         text  worker id that ran it ('' when unset)
--   node           text  node name ('' when unset)
--   pool           text  pool it ran in ('' when unset)
--   driver         text  driver it ran with ('' when unset)
--   model          text  model id ('' when unset)
--   source         text  round | text | history
--   started_at     timestamptz
--   finished_at    timestamptz  NULL while running
--   outcome        text  running | done | failed | ...
--   duration_ms    bigint  NULL while running
--   input_tokens   bigint  NULL when uncounted
--   output_tokens  bigint  NULL when uncounted
--   est_cost_usd   numeric(12,6)  estimate at start (nullable)
--   cost_usd       numeric(12,6)  measured cost (nullable)
--   kwh            double precision  energy (nullable)
--   power_cost_usd numeric(12,6)  energy cost (nullable)
--   error          text  failure text (nullable)
--
-- Oldest attempt first, so the panel reads top-down like the job.

SELECT run_id, job_id, attempt, worker, node, pool, driver, model,
       source, started_at, finished_at, outcome, duration_ms,
       input_tokens, output_tokens, est_cost_usd, cost_usd, kwh,
       power_cost_usd, error
FROM job_runs
WHERE job_id = $1
ORDER BY attempt, started_at;