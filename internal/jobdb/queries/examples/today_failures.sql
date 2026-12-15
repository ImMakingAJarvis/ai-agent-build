-- today's failures
SELECT id, title, driver, finished_at, left(state->>'error', 120) AS error
FROM jobs WHERE status = 'failed' AND finished_at >= date_trunc('day', now())
ORDER BY finished_at DESC;