#!/bin/sh
set -e

PORT="${PORT:-7860}"

echo "Starting Temporal dev server on 127.0.0.1:7233..."
temporal server start-dev --ip 127.0.0.1 --port 7233 --headless >/tmp/temporal.log 2>&1 &

echo "Starting Go orchestrator API & worker on :8080..."
TEMPORAL_ADDRESS=127.0.0.1:7233 HTTP_ADDR=:8080 orchestrator >/tmp/orchestrator.log 2>&1 &

echo "Starting Next.js Control Plane UI on 0.0.0.0:${PORT}..."
cd /app/web
PORT="${PORT}" HOSTNAME=0.0.0.0 INTERNAL_API_URL=http://127.0.0.1:8080 exec node server.js
