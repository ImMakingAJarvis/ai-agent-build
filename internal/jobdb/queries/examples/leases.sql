-- who is running what, and how long their lease has left
SELECT id, title, lease_owner, lease_until - now() AS lease_left FROM jobs
WHERE status IN ('claimed', 'running', 'paused') ORDER BY lease_until;