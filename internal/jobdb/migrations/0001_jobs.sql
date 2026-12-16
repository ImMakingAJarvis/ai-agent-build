-- Generated columns need an IMMUTABLE function. The store writes RFC3339
-- with a zone, so the cast does not depend on the session TimeZone.
-- Empty, Go's zero time, or garbage -> NULL (a bad timestamp must never
-- block a write).
CREATE FUNCTION jarvis_ts(t text) RETURNS timestamptz
LANGUAGE plpgsql IMMUTABLE AS $$
BEGIN
  IF t IS NULL OR t = '' OR t LIKE '0001-01-01%' THEN RETURN NULL; END IF;
  RETURN t::timestamptz;
EXCEPTION WHEN others THEN RETURN NULL;
END $$;

CREATE TABLE jobs (
  id          text PRIMARY KEY
              CHECK (id <> '' AND id NOT IN ('.', '..') AND strpos(id, '/') = 0),
  spec        jsonb NOT NULL,                 -- job.json, the Go Spec
  state       jsonb NOT NULL,                 -- state.json, the Go State
  pool        text  NOT NULL,                 -- PoolFor(spec)
  grp         text  NOT NULL,                 -- Spec.Group() (pq-2)
  affinity    text  NOT NULL DEFAULT 'box',   -- node name or 'any'
  lease_owner text,                           -- worker id while claimed
  lease_until timestamptz,
  version     bigint NOT NULL DEFAULT 1,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  -- derived from the documents; never written by the code
  status      text GENERATED ALWAYS AS (state->>'status') STORED,
  title       text GENERATED ALWAYS AS (spec->>'title') STORED,
  driver      text GENERATED ALWAYS AS (coalesce(nullif(spec->>'driver', ''), 'local')) STORED,
  class       text GENERATED ALWAYS AS (spec->>'class') STORED,
  owner       text GENERATED ALWAYS AS (coalesce(nullif(spec->>'owner', ''), 'nathan')) STORED,
  epic        text GENERATED ALWAYS AS (spec->>'epic') STORED,
  priority    int  GENERATED ALWAYS AS (((spec->>'priority')::numeric)::int) STORED,
  created_at  timestamptz GENERATED ALWAYS AS (jarvis_ts(spec->>'created_at')) STORED,
  claimed_at  timestamptz GENERATED ALWAYS AS (jarvis_ts(state->>'claimed_at')) STORED,
  started_at  timestamptz GENERATED ALWAYS AS (jarvis_ts(state->>'started_at')) STORED,
  finished_at timestamptz GENERATED ALWAYS AS (jarvis_ts(state->>'finished_at')) STORED,
  not_before  timestamptz GENERATED ALWAYS AS (jarvis_ts(state->>'not_before')) STORED
);
CREATE INDEX jobs_status     ON jobs (status);
CREATE INDEX jobs_pool_ready ON jobs (pool, affinity) WHERE status = 'ready';
CREATE INDEX jobs_grp        ON jobs (grp);
CREATE INDEX jobs_lease      ON jobs (lease_until) WHERE lease_owner IS NOT NULL;
CREATE INDEX jobs_created    ON jobs (created_at);
CREATE INDEX jobs_finished   ON jobs (finished_at);
CREATE INDEX jobs_tags       ON jobs USING gin ((spec->'tags'));
CREATE INDEX jobs_deps       ON jobs USING gin ((spec->'depends_on'));

CREATE TABLE job_events (
  seq         bigserial PRIMARY KEY,           -- the ledger offset
  at          timestamptz NOT NULL DEFAULT clock_timestamp(),
  job_id      text NOT NULL,                   -- no FK: the ledger outlives a purge
  event       text NOT NULL,
  from_status text,
  to_status   text,
  actor       text NOT NULL,
  db_user     text NOT NULL DEFAULT current_user,
  detail      jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX job_events_job ON job_events (job_id, seq);
CREATE INDEX job_events_at  ON job_events (at);
CREATE INDEX job_events_ev  ON job_events (event, at);
CREATE FUNCTION job_events_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'job_events is append-only'; END $$;
CREATE TRIGGER job_events_append_only BEFORE UPDATE OR DELETE ON job_events
  FOR EACH ROW EXECUTE FUNCTION job_events_append_only();

CREATE TABLE job_runs (
  run_id         bigserial PRIMARY KEY,
  job_id         text NOT NULL,
  attempt        int  NOT NULL DEFAULT 1,
  worker         text NOT NULL DEFAULT '',
  node           text NOT NULL DEFAULT '',
  pool           text NOT NULL DEFAULT '',
  driver         text NOT NULL DEFAULT '',
  model          text NOT NULL DEFAULT '',
  source         text NOT NULL,                -- round | text | history
  started_at     timestamptz NOT NULL,
  finished_at    timestamptz,
  outcome        text NOT NULL DEFAULT 'running',
  duration_ms    bigint,
  input_tokens   bigint,
  output_tokens  bigint,
  est_cost_usd   numeric(12,6),
  cost_usd       numeric(12,6),
  kwh            double precision,
  power_cost_usd numeric(12,6),
  error          text,
  UNIQUE (job_id, started_at)
);
CREATE INDEX job_runs_started ON job_runs (started_at);
CREATE INDEX job_runs_model   ON job_runs (model, started_at);

CREATE TABLE job_outbox (
  id           bigserial PRIMARY KEY,
  created_at   timestamptz NOT NULL DEFAULT now(),
  job_id       text NOT NULL,
  routing_key  text NOT NULL,                  -- '<pool>.<affinity>'
  reason       text NOT NULL,
  published_at timestamptz
);
CREATE INDEX job_outbox_pending ON job_outbox (id) WHERE published_at IS NULL;
CREATE FUNCTION job_outbox_notify() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN PERFORM pg_notify('job_outbox', NEW.id::text); RETURN NEW; END $$;
CREATE TRIGGER job_outbox_notify AFTER INSERT ON job_outbox
  FOR EACH ROW EXECUTE FUNCTION job_outbox_notify();

CREATE TABLE job_files (
  job_id     text NOT NULL,
  name       text NOT NULL,                    -- continuation.md|continuation.json|results.json|wake.json
  body       bytea NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (job_id, name)
);

CREATE TABLE store_settings (
  name       text PRIMARY KEY,
  value      text NOT NULL,                    -- the same text the file held
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE workers (
  worker_id  text PRIMARY KEY,                 -- '<node>/<lane-or-pool>/<n>'
  node       text NOT NULL,
  pool       text NOT NULL,
  info       jsonb NOT NULL DEFAULT '{}'::jsonb,   -- version, pid, model, vram
  started_at timestamptz NOT NULL DEFAULT now(),
  last_seen  timestamptz NOT NULL DEFAULT now(),
  job_id     text
);

CREATE VIEW jobs_v AS
SELECT id, status, title, driver, class, priority, owner, epic, pool, affinity,
       created_at, claimed_at, started_at, finished_at,
       state->>'duration' AS duration, state->>'model' AS model,
       state->>'ran_with' AS ran_with, state->>'pr_url' AS pr_url,
       state->>'summary' AS summary, state->>'error' AS error,
       spec->'depends_on' AS depends_on, spec->'tags' AS tags,
       lease_owner, lease_until, updated_at
FROM jobs;

CREATE VIEW runs_v AS
SELECT r.*, r.finished_at - r.started_at AS wall, j.title, j.owner, j.epic
FROM job_runs r LEFT JOIN jobs j ON j.id = r.job_id;

-- Rights. Explicit table lists (not "ALL TABLES IN SCHEMA public") so the
-- test schema gets the same grants.
GRANT SELECT ON jobs, job_events, job_runs, job_outbox, job_files,
                store_settings, workers, jobs_v, runs_v TO jarvis_read;
GRANT SELECT, INSERT, UPDATE, DELETE ON jobs, job_runs, job_outbox, job_files,
                store_settings, workers TO jarvis_app;
GRANT SELECT, INSERT ON job_events TO jarvis_app;
GRANT SELECT ON jobs_v, runs_v TO jarvis_app;
GRANT SELECT, INSERT, UPDATE ON jobs, job_runs, job_files, store_settings,
                workers TO jarvis_worker;
GRANT SELECT, INSERT ON job_events, job_outbox TO jarvis_worker;
GRANT USAGE ON SEQUENCE job_events_seq_seq, job_runs_run_id_seq,
                job_outbox_id_seq TO jarvis_app, jarvis_worker;
ALTER DEFAULT PRIVILEGES FOR ROLE jarvis_owner IN SCHEMA public
  GRANT SELECT ON TABLES TO jarvis_read;
