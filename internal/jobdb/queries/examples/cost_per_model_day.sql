-- cost and time per model per day, last 30 days
SELECT date_trunc('day', started_at) AS day, model, count(*) AS runs,
       sum(finished_at - started_at) AS wall, sum(cost_usd) AS cost_usd,
       sum(input_tokens) AS tok_in, sum(output_tokens) AS tok_out, sum(kwh) AS kwh
FROM job_runs WHERE started_at > now() - interval '30 days'
GROUP BY 1, 2 ORDER BY 1 DESC, cost_usd DESC NULLS LAST;