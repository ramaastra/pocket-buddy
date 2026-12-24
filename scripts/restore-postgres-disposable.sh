#!/usr/bin/env bash
set -euo pipefail
umask 077

if [[ $# -ne 1 || -z "${RESTORE_DATABASE_URL:-}" ]]; then
	echo 'usage: RESTORE_DATABASE_URL=<local disposable URL> scripts/restore-postgres-disposable.sh BACKUP.pgdump.gpg' >&2
	exit 2
fi
backup_file="$1"
for command in pg_restore psql gpg python3; do
	command -v "$command" >/dev/null || { echo "required command missing: $command" >&2; exit 2; }
done
[[ -f "$backup_file" && "$backup_file" == *.pgdump.gpg ]] || { echo 'backup file is missing or has an unexpected extension' >&2; exit 2; }

# Require a disposable database name and loopback destination. Even a private
# network address can point to a production database, so fail closed there.
python3 - <<'PY'
import ipaddress
import os
import sys
from urllib.parse import unquote, urlsplit

url = urlsplit(os.environ["RESTORE_DATABASE_URL"])
name = unquote(url.path.lstrip("/"))
if url.scheme not in ("postgres", "postgresql") or not name.startswith("pocket_buddy_restore_"):
    sys.exit("restore refused: destination database must be named pocket_buddy_restore_*\n")
host = url.hostname or ""
try:
    address = ipaddress.ip_address(host)
except ValueError:
    if host != "localhost":
        sys.exit("restore refused: destination host must be localhost/loopback\n")
else:
    if not address.is_loopback:
        sys.exit("restore refused: destination host must be localhost/loopback\n")
PY

server_identity="$(psql --no-psqlrc --tuples-only --no-align --set=ON_ERROR_STOP=1 --dbname="$RESTORE_DATABASE_URL" --command="SELECT current_database() || '|' || coalesce(inet_server_addr()::text, 'local')")"
python3 - "$server_identity" <<'PY'
import ipaddress
import sys

database, separator, address_text = sys.argv[1].partition("|")
if not separator or not database.startswith("pocket_buddy_restore_"):
    sys.exit("restore refused: database identity does not match the disposable prefix\n")
if address_text != "local":
    address = ipaddress.ip_interface(address_text).ip
    if not address.is_loopback:
        sys.exit("restore refused: PostgreSQL server must use a loopback address\n")
PY

existing="$(psql --no-psqlrc --tuples-only --no-align --set=ON_ERROR_STOP=1 --dbname="$RESTORE_DATABASE_URL" --command="SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relkind IN ('r','p')")"
[[ "$existing" == "0" ]] || { echo 'restore refused: destination database is not empty' >&2; exit 2; }

# Validate the encrypted archive before touching the empty destination.
gpg --batch --quiet --decrypt "$backup_file" | pg_restore --list >/dev/null
gpg --batch --quiet --decrypt "$backup_file" |
	pg_restore --exit-on-error --single-transaction --no-owner --no-acl --dbname="$RESTORE_DATABASE_URL"

migration_state="$(psql --no-psqlrc --tuples-only --no-align --set=ON_ERROR_STOP=1 --dbname="$RESTORE_DATABASE_URL" --command="SELECT version::text || '|' || dirty::text FROM schema_migrations LIMIT 1")"
[[ "$migration_state" =~ ^[0-9]+\|false$ ]] || { echo 'restore finished without a clean migration version' >&2; exit 1; }
echo "Disposable restore validated at migration ${migration_state%%|*}"
