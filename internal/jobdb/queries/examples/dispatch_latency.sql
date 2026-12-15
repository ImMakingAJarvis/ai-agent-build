-- dispatch latency (pgq-20): ready -> claimed per job, last day.
-- The median should be under 5 s for cloud jobs when a worker was idle.
SELECT e.job_id, c.at - e.at AS ready_to_claim FROM job_events e
JOIN LATERAL (SELECT at FROM job_events c WHERE c.job_id = e.job_id
  AND c.event = 'claimed' AND c.seq > e.seq ORDER BY c.seq LIMIT 1) c ON true
WHERE e.to_status = 'ready' AND e.at > now() - interval '1 day';