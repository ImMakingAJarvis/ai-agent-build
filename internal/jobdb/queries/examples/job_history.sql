-- everything that happened to one job (swap in the id you care about)
SELECT seq, at, event, from_status, to_status, actor, detail
FROM job_events WHERE job_id = 'pq-4' ORDER BY seq;