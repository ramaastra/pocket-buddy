#!/usr/bin/env bash
set -euo pipefail

project_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$project_root"

database="pocket_buddy_image_smoke_$$"
port=18081
image="pocket-buddy-api-image-smoke:$$"
container="pocket-buddy-api-image-smoke-$$"
database_url="postgres://pocket_buddy:local_dev_only@127.0.0.1:5432/${database}?sslmode=disable"

cleanup() {
	docker rm --force "$container" >/dev/null 2>&1 || true
	docker image rm "$image" >/dev/null 2>&1 || true
	docker compose --env-file /dev/null exec --no-TTY db dropdb -U pocket_buddy "$database" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker compose --env-file /dev/null exec --no-TTY db createdb -U pocket_buddy "$database"
docker build --file services/api/Dockerfile --tag "$image" services/api
docker run --detach --name "$container" --network host \
	--env "DATABASE_URL=$database_url" \
	--env MAIL_PROVIDER=mailpit \
	--env "PORT=$port" \
	"$image" >/dev/null

ready=false
for _ in {1..30}; do
	if curl --fail --silent "http://127.0.0.1:$port/api/health" | grep -q '"status":"ok"'; then
		ready=true
		break
	fi
	sleep 1
done
if [[ "$ready" != true ]]; then
	docker logs "$container"
	printf 'production API image did not become database-ready\n' >&2
	exit 1
fi
curl --fail --silent "http://127.0.0.1:$port/api/live" | grep -q '"status":"ok"'
