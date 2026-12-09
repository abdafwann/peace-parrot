#!/bin/sh
# Runs backup-db.sh every BACKUP_INTERVAL_HOURS (default 24). Used by the
# docker-compose "backup" service.
set -u
INTERVAL_HOURS="${BACKUP_INTERVAL_HOURS:-24}"
case "${INTERVAL_HOURS}" in
    ''|*[!0-9]*|0) echo "BACKUP_INTERVAL_HOURS='${INTERVAL_HOURS}' is not a positive whole number; using 24" >&2; INTERVAL_HOURS=24 ;;
esac
# Give the app a moment to create and migrate the database on first start.
sleep "${BACKUP_START_DELAY_SECONDS:-60}"
while true; do
    /app/scripts/backup-db.sh || echo "[$(date)] BACKUP FAILED" >&2
    sleep $((INTERVAL_HOURS * 3600))
done
