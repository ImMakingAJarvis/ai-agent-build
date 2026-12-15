-- jobs per owner this week (since Monday 00:00, viewer-local week start)
SELECT owner, count(*) AS jobs,
       count(*) FILTER (WHERE status = 'done') AS done,
       count(*) FILTER (WHERE status = 'failed') AS failed,
       count(*) FILTER (WHERE status IN ('ready', 'waiting', 'parked')) AS open
FROM jobs
WHERE created_at >= date_trunc('week', now())
GROUP BY 1 ORDER BY 2 DESC;