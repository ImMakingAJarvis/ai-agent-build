-- failures per day, last 30 days, from the append-only ledger
-- (dashboard /stats panel 3).
SELECT date_trunc('day', at) AS day, count(*) AS failures
FROM job_events
WHERE event = 'failed' AND at > now() - interval '30 days'
GROUP BY 1
ORDER BY 1 DESC;