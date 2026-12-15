# Memory service runtime. Code is the pinned deploy point /opt/jarvis-memory
# (bind-mounted read-only by docker-compose.yml); DB + ONNX model live in
# ~/.local/share/jarvis (mounted). The job queue is read through jobsdb
# (scripts/jobsdb.py), which needs the same data dir mounted so
# <dataDir>/tls/jarvis-ca.crt and <dataDir>/settings/ (the backend mode
# file) are reachable — psycopg[binary] below is the database read path.
FROM python:3.14-slim
RUN pip install --no-cache-dir \
    fastapi "uvicorn[standard]" onnxruntime tokenizers numpy pydantic \
    "psycopg[binary]"
USER 1001:1001
# No ENTRYPOINT: docker-compose.yml passes the full command (memory and
# memory-reindex differ), so an entrypoint here would duplicate the script
# path as an extra argument and crash argparse.
