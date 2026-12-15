-- the ledger for the last hour, newest first
SELECT seq, at, job_id, event, from_status, to_status, actor,
       left(detail::text, 80) AS detail
FROM job_events
WHERE at > now() - interval '1 hour'
ORDER BY seq DESC;