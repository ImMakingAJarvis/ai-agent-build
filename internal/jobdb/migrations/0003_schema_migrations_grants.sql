-- Every process calls jobdb.Require at start, which reads
-- schema_migrations. 0001 granted nothing on it, so a service connecting as
-- its own role could not tell which schema it was on.
GRANT SELECT ON schema_migrations TO jarvis_app, jarvis_worker, jarvis_read;
