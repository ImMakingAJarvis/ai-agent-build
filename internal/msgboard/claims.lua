-- Atomic claim operations for msgboard.
-- KEYS[1] = claims hash key (jarvis:board:claims:<channel>)
-- KEYS[2] = claims expiry hash key (jarvis:board:claims-expiry:<channel>)
-- ARGV[1] = job identity
-- ARGV[2] = current timestamp (unix nanos)
-- ARGV[3] = TTL in nanoseconds
-- ARGV[4..N] = paths to claim

local claims_key = KEYS[1]
local expiry_key = KEYS[2]
local job = ARGV[1]
local now = tonumber(ARGV[2])
local ttl = tonumber(ARGV[3])

-- First, drop expired entries from the claims hash.
local claims = redis.call('HGETALL', claims_key)
local to_remove = {}

for i = 1, #claims, 2 do
    local path = claims[i]
    local claimed_by = claims[i+1]
    local expiry_str = redis.call('HGET', expiry_key, path)

    if expiry_str then
        local expiry = tonumber(expiry_str)
        if now >= expiry then
            -- This entry is expired, mark it for removal.
            table.insert(to_remove, path)
        end
    else
        -- No expiry recorded, treat as expired.
        table.insert(to_remove, path)
    end
end

-- Remove expired entries.
for _, path in ipairs(to_remove) do
    redis.call('HDEL', claims_key, path)
    redis.call('HDEL', expiry_key, path)
end

-- Now check for conflicts with the requested paths.
-- A conflict occurs when:
-- 1. The exact path is already claimed by a different job.
-- 2. A prefix conflict exists: if one path is a directory (ends with "/")
--    and the other is a file under that directory, or vice versa.
-- 3. Self-conflicts (same job) are NOT reported.

local conflicts = {}

for i = 4, #ARGV do
    local path = ARGV[i]

    -- Check if this exact path is claimed by someone else.
    local existing_job = redis.call('HGET', claims_key, path)
    if existing_job and existing_job ~= job then
        table.insert(conflicts, {path, existing_job})
    end

    -- Check for prefix conflicts in both directions.
    -- Get all current claims and check if any conflict with this path.
    local all_claims = redis.call('HGETALL', claims_key)
    for j = 1, #all_claims, 2 do
        local existing_path = all_claims[j]
        local existing_job = all_claims[j+1]

        -- Skip if it's the same job (self-conflict).
        if existing_job ~= job then
            -- Check if existing_path is a prefix of path (directory conflict).
            if existing_path:sub(-1) == "/" and path:sub(1, #existing_path) == existing_path then
                table.insert(conflicts, {path, existing_job})
            end

            -- Check if path is a prefix of existing_path (reverse directory conflict).
            if path:sub(-1) == "/" and existing_path:sub(1, #path) == path then
                table.insert(conflicts, {existing_path, existing_job})
            end
        end
    end
end

-- If there are conflicts, return them without writing anything.
if #conflicts > 0 then
    local result = {}
    for _, conflict in ipairs(conflicts) do
        table.insert(result, conflict[1])
        table.insert(result, conflict[2])
    end
    return result
end

-- No conflicts, claim all the paths atomically.
for i = 4, #ARGV do
    local path = ARGV[i]
    redis.call('HSET', claims_key, path, job)
    redis.call('HSET', expiry_key, path, now + ttl)
end

-- Return success indicator.
return {}