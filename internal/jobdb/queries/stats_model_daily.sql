-- per model per day, last 30 days: runs, total and median wall time,
-- tokens in and out, cost, kWh, power cost (dashboard /stats panel 1).
SELECT date_trunc('day', started_at) AS day,
       coalesce(nullif(model, ''), '(unknown)') AS model,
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