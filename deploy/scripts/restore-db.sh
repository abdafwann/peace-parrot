#!/bin/sh
# ==============================================================================
# Restore Roompeak from backups made by backup-db.sh.
# Stop the server first (docker compose stop app / systemctl stop roompeak).
#
# Usage: restore-db.sh <db-backup.db.gz> [uploads-backup.tar.gz]
# ==============================================================================
set -eu

if [ "$#" -lt 1 ] || [ "$#" -gt 2 ]; then
    echo "Usage: $0 <peace_parrot_backup_*.db.gz> [peace_parrot_uploads_*.tar.gz]"
    exit 1
fi

DB_ARCHIVE="$1"
UPLOADS_ARCHIVE="${2:-}"
TARGET_DB="${DB_PATH:-./peace-parrot.db}"
UPLOADS_DIR="${UPLOADS_DIR:-./uploads}"

for f in "${DB_ARCHIVE}" ${UPLOADS_ARCHIVE:+"${UPLOADS_ARCHIVE}"}; do
    if [ ! -f "$f" ]; then
        echo "ERROR: $f not found" >&2
        exit 1
    fi
done

if [ -n "${UPLOADS_ARCHIVE}" ]; then
    # Restoring empties UPLOADS_DIR first, so be sure it is really the uploads
    # directory, and that the archive is readable before touching anything.
    case "$(basename "${UPLOADS_DIR}")" in
        uploads) ;;
        *) echo "ERROR: UPLOADS_DIR (${UPLOADS_DIR}) must be a directory named 'uploads'" >&2; exit 1 ;;
    esac
    if ! tar -tzf "${UPLOADS_ARCHIVE}" >/dev/null; then
        echo "ERROR: ${UPLOADS_ARCHIVE} is not a readable archive; nothing was changed" >&2
        exit 1
    fi
fi

echo "WARNING: this replaces the database at ${TARGET_DB}${UPLOADS_ARCHIVE:+ and the files in ${UPLOADS_DIR}}."
echo "Make sure the server is stopped."
printf "Proceed? (y/N): "
read -r CONFIRM
case "${CONFIRM}" in
    [Yy]*) ;;
    *) echo "Restore canceled."; exit 0 ;;
esac

TMP_DB="${TARGET_DB}.restore-tmp"
gunzip -c "${DB_ARCHIVE}" > "${TMP_DB}"
if [ "$(sqlite3 "${TMP_DB}" 'PRAGMA integrity_check;')" != "ok" ]; then
    rm -f "${TMP_DB}"
    echo "ERROR: backup failed integrity check; nothing was changed" >&2
    exit 1
fi
# Sessions revoked after the backup (logout, ban, password change) must not
# come back to life, so everyone signs in again after a restore.
sqlite3 "${TMP_DB}" "DELETE FROM sessions;" 2>/dev/null || true
rm -f "${TARGET_DB}-wal" "${TARGET_DB}-shm"
mv "${TMP_DB}" "${TARGET_DB}"
echo "Database restored from ${DB_ARCHIVE} (all users must sign in again)"

if [ -n "${UPLOADS_ARCHIVE}" ]; then
    mkdir -p "${UPLOADS_DIR}"
    find "${UPLOADS_DIR}" -mindepth 1 -delete
    tar -xzf "${UPLOADS_ARCHIVE}" -C "${UPLOADS_DIR}"
    echo "Uploads restored from ${UPLOADS_ARCHIVE}"
fi
