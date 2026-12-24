#!/usr/bin/env bash
set -euo pipefail
umask 077

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
backup_file="${BACKUP_FILE:-}"
if [[ -z "${DATABASE_URL:-}" || -z "${BACKUP_GPG_RECIPIENT:-}" || -z "$backup_file" ]]; then
	echo 'DATABASE_URL, BACKUP_GPG_RECIPIENT, and BACKUP_FILE are required' >&2
	exit 2
fi
for command in pg_dump pg_restore gpg realpath mktemp python3; do
	command -v "$command" >/dev/null || { echo "required command missing: $command" >&2; exit 2; }
done
[[ "$backup_file" == *.pgdump.gpg ]] || { echo 'BACKUP_FILE must end in .pgdump.gpg' >&2; exit 2; }
[[ "$backup_file" == /* ]] || { echo 'BACKUP_FILE must be an absolute path outside the repository' >&2; exit 2; }
destination_dir="$(dirname "$backup_file")"
mkdir -p "$destination_dir"
destination_dir="$(realpath "$destination_dir")"
case "$destination_dir/$(basename "$backup_file")" in
	"$repo_root"/*) echo 'refusing to place a database backup inside the Git worktree' >&2; exit 2 ;;
esac
backup_file="$destination_dir/$(basename "$backup_file")"
[[ ! -e "$backup_file" ]] || { echo 'backup destination already exists; choose a new name' >&2; exit 2; }
temporary_file="$(mktemp "$destination_dir/.pocket-buddy-backup.XXXXXX")"
trap 'rm -f "$temporary_file"' EXIT

# Avoid putting a connection URI (and its password) in pg_dump's process args.
# Decode libpq fields into shell-quoted exports held in this process only.
connection_exports="$(python3 - <<'PY'
import os
import shlex
from urllib.parse import parse_qs, unquote, urlsplit

url = urlsplit(os.environ['DATABASE_URL'])
if url.scheme not in ('postgres', 'postgresql') or not url.hostname or not url.path.lstrip('/'):
    raise SystemExit('DATABASE_URL must be a PostgreSQL connection URI')
query = parse_qs(url.query)
fields = {
    'PGHOST': url.hostname,
    'PGPORT': str(url.port or 5432),
    'PGUSER': unquote(url.username or ''),
    'PGPASSWORD': unquote(url.password or ''),
    'PGDATABASE': unquote(url.path.lstrip('/')),
}
if query.get('sslmode'):
    fields['PGSSLMODE'] = query['sslmode'][0]
for key, value in fields.items():
    print('export ' + key + '=' + shlex.quote(value))
PY
)" || { echo 'could not parse DATABASE_URL; backup refused' >&2; exit 2; }
[[ -n "$connection_exports" ]] || { echo 'DATABASE_URL parsing produced no connection settings; backup refused' >&2; exit 2; }
eval "$connection_exports"
unset connection_exports
unset DATABASE_URL

# The database archive is piped directly into GPG; plaintext never reaches disk.
pg_dump --format=custom --no-owner --no-acl |
	gpg --batch --yes --encrypt --recipient "$BACKUP_GPG_RECIPIENT" --output "$temporary_file"
chmod 600 "$temporary_file"
mv -- "$temporary_file" "$backup_file"
trap - EXIT
echo "Encrypted backup created: $backup_file"
