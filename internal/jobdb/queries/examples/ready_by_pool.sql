-- what is waiting to run, by pool
SELECT pool, affinity, count(*) FROM jobs
WHERE status = 'ready' GROUP BY 1, 2 ORDER BY 3 DESC;