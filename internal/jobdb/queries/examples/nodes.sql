-- nodes.sql — the workers panel: every registered worker, how fresh
-- its heartbeat is, and the lease state of the job it holds.
--
-- Parameters:
--   $1 interval — the freshness threshold; a worker whose last_seen is
--                 older than now() - $1 counts as not alive.
--
-- Columns, in order:
--   worker_id    text  '<node>/<lane-or-pool>/<n>' (workers PK)
--   node         text  node name
--   pool         text  pool the worker serves
--   started_at   timestamptz when the worker registered
--   last_seen    timestamptz last heartbeat
--   alive        bool  last_seen >= now() - $1
--   job_id       text  the job the worker holds (nullable)
--   lease_owner  text  jobs.lease_owner of that job (nullable)
--   lease_until  timestamptz lease expiry of that job (nullable)
--   lease_active bool  the lease is held and not yet expired
--
-- One row per worker: the join is on workers.job_id (the job the
-- worker itself records), so a worker never fans out. lease_active is
-- false when the worker holds no job or its lease has expired — the
-- reaper takes those back.

SELECT w.worker_id,
       w.node,
       w.pool,
       w.started_at,
       w.last_seen,
       (w.last_seen >= now() - $1::interval) AS alive,
       w.job_id,
       j.lease_owner,
       j.lease_until,
       (j.lease_owner IS NOT NULL
        AND j.lease_until IS NOT NULL
        AND j.lease_until > now()) AS lease_active
FROM workers w
LEFT JOIN jobs j ON j.id = w.job_id
ORDER BY w.worker_id;