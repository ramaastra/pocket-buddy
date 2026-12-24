#!/usr/bin/env bash
set -euo pipefail
umask 077

project_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$project_root"
compose_owned=false
if [[ -z "${COMPOSE_PROJECT_NAME:-}" ]]; then
	export COMPOSE_PROJECT_NAME="pocket-buddy-backup-test-$$"
	compose_owned=true
fi
source_db="pocket_buddy_backup_source_$$"
restore_db="pocket_buddy_restore_test_$$"
api_image="pocket-buddy-backup-test:$$"
api_container="pocket-buddy-backup-test-$$"
api_port=18082
temp_root="$(mktemp -d /tmp/pocket-buddy-backup-test.XXXXXX)"
export GNUPGHOME="$temp_root/gnupg"
mkdir -m 700 "$GNUPGHOME"
mkdir -p "$temp_root/bin"

cleanup() {
	docker rm --force "$api_container" >/dev/null 2>&1 || true
	docker image rm "$api_image" >/dev/null 2>&1 || true
	docker compose --env-file /dev/null exec --no-TTY db dropdb -U pocket_buddy "$source_db" >/dev/null 2>&1 || true
	docker compose --env-file /dev/null exec --no-TTY db dropdb -U pocket_buddy "$restore_db" >/dev/null 2>&1 || true
	if [[ "$compose_owned" == true ]]; then
		docker compose --env-file /dev/null down --volumes --remove-orphans >/dev/null 2>&1 || true
	fi
	rm -rf "$temp_root"
}
trap cleanup EXIT

for command in docker gpg curl python3; do
	command -v "$command" >/dev/null || { echo "required command missing: $command" >&2; exit 2; }
done
if [[ "$compose_owned" == true ]]; then
	docker compose --env-file /dev/null up --detach --wait db
fi
docker compose --env-file /dev/null exec --no-TTY db pg_isready -U pocket_buddy -d pocket_buddy >/dev/null
docker compose --env-file /dev/null exec --no-TTY db createdb -U pocket_buddy "$source_db"
docker compose --env-file /dev/null exec --no-TTY db createdb -U pocket_buddy "$restore_db"

# Host wrappers use PostgreSQL 17 client binaries inside the disposable service.
for command in pg_dump pg_restore psql; do
	cat >"$temp_root/bin/$command" <<'WRAPPER'
#!/usr/bin/env bash
set -euo pipefail
environment=()
for variable in PGHOST PGPORT PGUSER PGPASSWORD PGDATABASE PGSSLMODE; do
	if [[ -n "${!variable:-}" ]]; then environment+=(--env "$variable=${!variable}"); fi
done
exec docker compose --env-file /dev/null exec --no-TTY "${environment[@]}" db "$(basename "$0")" "$@"
WRAPPER
	chmod 700 "$temp_root/bin/$command"
done
export PATH="$temp_root/bin:$PATH"

gpg --batch --pinentry-mode loopback --passphrase '' --quick-generate-key 'Pocket Buddy local backup exercise <backup-test@example.test>' rsa2048 encr 1d >/dev/null 2>&1
recipient="$(gpg --batch --with-colons --list-keys backup-test@example.test | awk -F: '$1 == "fpr" { print $10; exit }')"
[[ -n "$recipient" ]] || { echo 'could not create disposable GPG encryption key' >&2; exit 1; }

invalid_backup_file="$temp_root/invalid-url.pgdump.gpg"
if DATABASE_URL='not-a-postgresql-uri' \
	PGHOST=127.0.0.1 PGPORT=5432 PGUSER=pocket_buddy PGPASSWORD=local_dev_only \
	PGDATABASE="$source_db" PGSSLMODE=disable \
	BACKUP_GPG_RECIPIENT="$recipient" BACKUP_FILE="$invalid_backup_file" \
	scripts/backup-postgres.sh >"$temp_root/invalid-url.log" 2>&1; then
	echo 'backup accepted a malformed DATABASE_URL and could fall back to inherited PG settings' >&2
	exit 1
fi
[[ ! -e "$invalid_backup_file" ]] || { echo 'malformed DATABASE_URL created a backup artifact' >&2; exit 1; }
echo 'PASS malformed DATABASE_URL is rejected without using inherited PG settings'

docker build --file services/api/Dockerfile --tag "$api_image" services/api >/dev/null
database_url="postgres://pocket_buddy:local_dev_only@127.0.0.1:5432/${source_db}?sslmode=disable"
docker run --detach --name "$api_container" --network host \
	--env "DATABASE_URL=$database_url" --env APP_ENV=test --env "PORT=$api_port" \
	--env MAIL_PROVIDER=mailpit "$api_image" >/dev/null
ready=false
for _ in {1..30}; do
	if curl --fail --silent "http://127.0.0.1:$api_port/api/health" >/dev/null; then ready=true; break; fi
	sleep 1
done
[[ "$ready" == true ]] || { docker logs "$api_container"; echo 'local API did not migrate backup source database' >&2; exit 1; }
docker rm --force "$api_container" >/dev/null

user_id="$(python3 -c 'import uuid; print(uuid.uuid4())')"
category_id="$(python3 -c 'import uuid; print(uuid.uuid4())')"
transaction_id="$(python3 -c 'import uuid; print(uuid.uuid4())')"
docker compose --env-file /dev/null exec --no-TTY db psql -U pocket_buddy -d "$source_db" -v ON_ERROR_STOP=1 \
	--command="INSERT INTO users (id,email,password_hash) VALUES ('$user_id','backup-test@example.test','synthetic'); INSERT INTO categories (id,user_id,name,kind) VALUES ('$category_id','$user_id','Backup test','expense'); INSERT INTO transactions (id,user_id,category_id,kind,amount,transaction_date,description) VALUES ('$transaction_id','$user_id','$category_id','expense',12345,'2026-01-02','synthetic backup validation');" >/dev/null

export DATABASE_URL="$database_url"
export BACKUP_GPG_RECIPIENT="$recipient"
export BACKUP_FILE="$temp_root/synthetic.pgdump.gpg"
scripts/backup-postgres.sh
[[ "$(stat -c '%a' "$BACKUP_FILE")" == 600 ]] || { echo 'backup permissions are not 0600' >&2; exit 1; }

restore_url="postgres://pocket_buddy:local_dev_only@127.0.0.1:5432/${restore_db}?sslmode=disable"
if RESTORE_DATABASE_URL='postgres://fake:fake@prod.example.neon.tech/pocket_buddy_restore_prod?sslmode=require' scripts/restore-postgres-disposable.sh "$BACKUP_FILE" >/dev/null 2>&1; then
	echo 'restore guard accepted a public managed database URL' >&2
	exit 1
fi
RESTORE_DATABASE_URL="$restore_url" scripts/restore-postgres-disposable.sh "$BACKUP_FILE"

restored="$(psql --no-psqlrc --tuples-only --no-align --set=ON_ERROR_STOP=1 --dbname="$restore_url" --command="SELECT count(*) FROM transactions t JOIN categories c ON c.id=t.category_id AND c.user_id=t.user_id JOIN users u ON u.id=t.user_id WHERE t.id='$transaction_id' AND t.amount=12345 AND t.description='synthetic backup validation'")"
[[ "$restored" == 1 ]] || { echo 'restored synthetic financial data or relational integrity did not match' >&2; exit 1; }
echo 'PASS encrypted logical backup, local restore, migration version, representative records, and foreign-key relationships'
