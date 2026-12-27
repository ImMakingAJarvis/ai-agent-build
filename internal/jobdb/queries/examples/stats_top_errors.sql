-- top 10 first lines of the error over 7 days (dashboard /stats panel 4).
SELECT left(split_part(coalesce(state->>'error', ''), E'\n', 1), 160) AS first_line,
       count(*) AS failures
FROM jobs
WHERE status = 'failed'
  AND finished_at > now() - interval '7 days'
  AND coalesce(state->>'error', '') <> ''
GROUP BY 1
ORDER BY 2 DESC, 1
LIMIT 10;