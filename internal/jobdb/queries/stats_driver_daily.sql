-- the same as stats_model_daily.sql, per driver (dashboard /stats panel 2).
SELECT date_trunc('day', started_at) AS day,
       coalesce(nullif(driver, ''), '(unknown)') AS driver,
       count(*) AS runs,
       sum(finished_at - started_at) AS wall_total,
       percentile_cont(0.5) WITHIN GROUP (ORDER BY finished_at - started_at) AS wall_median,
       coalesce(sum(input_tokens), 0) AS tokens_in,
       coalesce(sum(output_tokens), 0) AS tokens_out,
       coalesce(sum(cost_usd), 0) AS cost_usd,
       coalesce(sum(kwh), 0) AS kwh,
       coalesce(sum(power_cost_usd), 0) AS power_cost_usd
FROM job_runs
WHERE started_at > now() - interval '30 days'
GROUP BY 1, 2
ORDER BY 1 DESC, runs DESC;