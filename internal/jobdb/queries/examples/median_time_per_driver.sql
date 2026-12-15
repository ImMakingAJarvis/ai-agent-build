-- median round time per driver, last 7 days
SELECT driver, count(*) AS runs,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY finished_at - started_at) AS median
FROM job_runs WHERE finished_at IS NOT NULL AND started_at > now() - interval '7 days'
GROUP BY 1 ORDER BY 2 DESC;