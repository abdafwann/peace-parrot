#!/bin/sh
# ==============================================================================
# Online backup for Roompeak: SQLite database (WAL-safe) + uploaded files.
# Uses SQLite's online backup API (.backup), so it is safe while the server runs.
#
# Paths default to the server's own defaults relative to the working
# directory (/app in Docker, /opt/roompeak on bare metal).
# ==============================================================================
set -eu

DB_PATH="${DB_PATH:-./peace-parrot.db}"
UPLOADS_DIR="${UPLOADS_DIR:-./uploads}"
BACKUP_DIR="${BACKUP_DIR:-./backups}"
RETENTION_DAYS="${RETENTION_DAYS:-14}"
case "${RETENTION_DAYS}" in
    ''|*[!0-9]*) echo "RETENTION_DAYS='${RETENTION_DAYS}' is not a whole number" >&2; exit 1 ;;
esac
TIMESTAMP=$(date +"%Y%m%d_%H%M%S")
DB_BACKUP="${BACKUP_DIR}/peace_parrot_backup_${TIMESTAMP}.db"
UPLOADS_BACKUP="${BACKUP_DIR}/peace_parrot_uploads_${TIMESTAMP}.tar.gz"

mkdir -p "${BACKUP_DIR}"
echo "[$(date)] Starting backup of ${DB_PATH}"

if [ ! -f "${DB_PATH}" ]; then
    echo "[$(date)] ERROR: Database file does not exist at ${DB_PATH}" >&2
    exit 1
fi

# Refuse to fill the disk: need room for a full copy of the database and
# uploads, with headroom (the live data usually shares this disk).
NEED_KB=$(( $(du -sk "${DB_PATH}" | cut -f1) + $( [ -d "${UPLOADS_DIR}" ] && du -sk "${UPLOADS_DIR}" | cut -f1 || echo 0) ))
FREE_KB=$(df -Pk "${BACKUP_DIR}" | awk 'NR==2 {print $4}')
if [ "${FREE_KB}" -lt $(( NEED_KB * 2 )) ]; then
    echo "[$(date)] ERROR: not enough free space in ${BACKUP_DIR}: ${FREE_KB} KB free, ~$(( NEED_KB * 2 )) KB needed. Lower RETENTION_DAYS or free disk space." >&2
    exit 1
fi

sqlite3 "${DB_PATH}" ".backup '${DB_BACKUP}'"
if [ "$(sqlite3 "${DB_BACKUP}" 'PRAGMA integrity_check;')" != "ok" ]; then
    echo "[$(date)] ERROR: backup failed integrity check, keeping it for inspection: ${DB_BACKUP}" >&2
    exit 1
fi
gzip -9 "${DB_BACKUP}"
echo "[$(date)] Database backup: ${DB_BACKUP}.gz ($(du -h "${DB_BACKUP}.gz" | cut -f1))"

if [ -d "${UPLOADS_DIR}" ]; then
    # Archive the directory's contents (paths start with ./) so restore does
    # not depend on the directory's name.
    tar -czf "${UPLOADS_BACKUP}" -C "${UPLOADS_DIR}" .
    echo "[$(date)] Uploads backup: ${UPLOADS_BACKUP} ($(du -h "${UPLOADS_BACKUP}" | cut -f1))"
else
    echo "[$(date)] No uploads directory at ${UPLOADS_DIR}; skipped"
fi

echo "[$(date)] Removing backups older than ${RETENTION_DAYS} days"
find "${BACKUP_DIR}" -type f \( -name 'peace_parrot_backup_*.db.gz' -o -name 'peace_parrot_uploads_*.tar.gz' \) -mtime +"${RETENTION_DAYS}" -delete
echo "[$(date)] Backup completed"
