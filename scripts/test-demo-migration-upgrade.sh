#!/usr/bin/env bash
set -euo pipefail
umask 077

project_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
api_dir="$project_root/services/api"
baseline_sha="8f18cdbb94ecdf822cfbe30aeb4c39060b74cbfb"
test_database_url="${TEST_DATABASE_URL:-}"
if [[ -z "$test_database_url" ]]; then
	echo 'TEST_DATABASE_URL must target the disposable local pocket_buddy_test database' >&2
	exit 2
fi

database_url_for() {
	python3 - "$test_database_url" "$1" <<'PY'
import ipaddress
import sys
from urllib.parse import urlsplit, urlunsplit

value, name = sys.argv[1:]
parsed = urlsplit(value)
host = parsed.hostname or ""
try:
    loopback = ipaddress.ip_address(host).is_loopback
except ValueError:
    loopback = host == "localhost"
if not loopback or parsed.path.lstrip("/") != "pocket_buddy_test":
    raise SystemExit("TEST_DATABASE_URL must use loopback and pocket_buddy_test")
print(urlunsplit((parsed.scheme, parsed.netloc, "/" + name, parsed.query, parsed.fragment)))
PY
}

temp_root="$(mktemp -d /tmp/pocket-buddy-migration-upgrade.XXXXXX)"
api_pid=""
required_db="pocket_buddy_upgrade_$$"
absent_db="pocket_buddy_absent_$$"
required_port=$((20000 + $$ % 30000))
absent_port=$((required_port + 1))
required_url="$(database_url_for "$required_db")"
absent_url="$(database_url_for "$absent_db")"

token_hash() {
	python3 - "$1" <<'PY'
import base64, hashlib, sys
print(base64.urlsafe_b64encode(hashlib.sha256(sys.argv[1].encode()).digest()).decode().rstrip("="))
PY
}
registered_session_hash="$(token_hash synthetic-registered-session)"
registered_csrf_hash="$(token_hash synthetic-registered-csrf)"
registered_verify_hash="$(token_hash synthetic-registered-verify)"
legacy_session_hash="$(token_hash synthetic-legacy-session)"
legacy_csrf_hash="$(token_hash synthetic-legacy-csrf)"
legacy_token_hash="$(token_hash synthetic-legacy-token)"

cleanup() {
	stop_api
	docker compose --env-file /dev/null exec --no-TTY db dropdb -U pocket_buddy --if-exists "$required_db" >/dev/null 2>&1 || true
	docker compose --env-file /dev/null exec --no-TTY db dropdb -U pocket_buddy --if-exists "$absent_db" >/dev/null 2>&1 || true
	rm -rf "$temp_root"
}
trap cleanup EXIT

git -C "$project_root" cat-file -e "${baseline_sha}^{commit}"
mkdir -p "$temp_root/baseline"
git -C "$project_root" archive "$baseline_sha" services/api/migrations | tar -x -C "$temp_root/baseline"
for version in {1..10}; do
	printf -v padded '%06d' "$version"
	compgen -G "$temp_root/baseline/services/api/migrations/${padded}_*.up.sql" >/dev/null || {
		echo "baseline migration ${padded} is missing" >&2
		exit 1
	}
done
[[ ! -f "$temp_root/baseline/services/api/migrations/000011_temporary_demo_accounts.up.sql" ]] || {
	echo 'verified production baseline unexpectedly includes migration 000011' >&2
	exit 1
}

docker compose --env-file /dev/null exec --no-TTY db createdb -U pocket_buddy "$required_db"
docker compose --env-file /dev/null exec --no-TTY db createdb -U pocket_buddy "$absent_db"

apply_baseline() {
	(cd "$api_dir" && go run -tags postgres github.com/golang-migrate/migrate/v4/cmd/migrate \
		-path "$temp_root/baseline/services/api/migrations" \
		-database "$1" goto 10)
}
apply_baseline "$required_url"
apply_baseline "$absent_url"

seed_registered() {
	docker compose --env-file /dev/null exec --no-TTY db psql -X -q -v ON_ERROR_STOP=1 \
		-U pocket_buddy -d "$1" <<SQL
INSERT INTO users (id,email,password_hash,email_verified_at,currency,locale,opening_balance,transaction_entry_default,name)
VALUES ('11000000-0000-4000-8000-000000000001','migration-owner@example.test','synthetic-password-hash',now(),'USD','en',98765,'manual','Migration Owner');
INSERT INTO users (id,email,password_hash,email_verified_at,currency,locale,deleted_at,name)
VALUES ('11000000-0000-4000-8000-000000000003','migration-deleted@example.test','synthetic-password-hash',now(),'IDR','id-ID',now()-interval '2 days','Deleted Fixture');
INSERT INTO sessions (id,user_id,token_hash,csrf_hash,expires_at)
VALUES ('12000000-0000-4000-8000-000000000001','11000000-0000-4000-8000-000000000001','$registered_session_hash','$registered_csrf_hash',now()+interval '8 hours');
INSERT INTO auth_tokens (id,user_id,token_hash,purpose,expires_at)
VALUES ('13000000-0000-4000-8000-000000000001','11000000-0000-4000-8000-000000000001','$registered_verify_hash','verify',now()+interval '8 hours');
INSERT INTO categories (id,user_id,name,kind,icon,color,deleted_at) VALUES
('21000000-0000-4000-8000-000000000001','11000000-0000-4000-8000-000000000001','Salary','income','briefcase','#365f43',NULL),
('21000000-0000-4000-8000-000000000002','11000000-0000-4000-8000-000000000001','Food','expense','utensils','#b4664b',NULL),
('21000000-0000-4000-8000-000000000003','11000000-0000-4000-8000-000000000001','Old category','expense','tag','#777777',now()-interval '1 day'),
('21000000-0000-4000-8000-000000000004','11000000-0000-4000-8000-000000000003','Deleted account category','expense','tag','#777777',now()-interval '2 days');
INSERT INTO transactions (id,user_id,category_id,kind,amount,transaction_date,merchant,note,description,deleted_at,purge_at) VALUES
('31000000-0000-4000-8000-000000000001','11000000-0000-4000-8000-000000000001','21000000-0000-4000-8000-000000000002','expense',4321,current_date,'Synthetic Cafe','Synthetic note','Registered active transaction',NULL,NULL),
('31000000-0000-4000-8000-000000000002','11000000-0000-4000-8000-000000000001','21000000-0000-4000-8000-000000000003','expense',1234,current_date,'Old Synthetic Cafe','Deleted fixture','Registered deleted transaction',now()-interval '1 day',now()+interval '29 days'),
('31000000-0000-4000-8000-000000000003','11000000-0000-4000-8000-000000000003','21000000-0000-4000-8000-000000000004','expense',2222,current_date,'Deleted account','Deleted fixture','Deleted account transaction',now()-interval '2 days',now()+interval '28 days');
INSERT INTO budgets (id,user_id,category_id,amount,period,week_starts_on,deleted_at) VALUES
('41000000-0000-4000-8000-000000000001','11000000-0000-4000-8000-000000000001','21000000-0000-4000-8000-000000000002',50000,'monthly',NULL,NULL),
('41000000-0000-4000-8000-000000000002','11000000-0000-4000-8000-000000000001','21000000-0000-4000-8000-000000000003',25000,'weekly',1,now()-interval '1 day');
INSERT INTO recurring_transactions (id,user_id,category_id,kind,amount,merchant,note,frequency,next_occurrence,end_date,remaining_occurrences,paused_at,anchor_date,description,deleted_at) VALUES
('51000000-0000-4000-8000-000000000001','11000000-0000-4000-8000-000000000001','21000000-0000-4000-8000-000000000002','expense',7500,'Synthetic Market','recurring note','monthly',current_date+7,NULL,NULL,NULL,current_date,'Registered recurring item',NULL),
('51000000-0000-4000-8000-000000000002','11000000-0000-4000-8000-000000000001','21000000-0000-4000-8000-000000000002','expense',3500,'Old Synthetic Market','deleted recurring','weekly',current_date+7,NULL,NULL,NULL,current_date,'Deleted recurring item',now()-interval '1 day');
INSERT INTO recurring_occurrences (id,recurring_transaction_id,user_id,scheduled_date,status,description,category_id,kind,amount,merchant,note,deleted_at) VALUES
('61000000-0000-4000-8000-000000000001','51000000-0000-4000-8000-000000000001','11000000-0000-4000-8000-000000000001',current_date+7,'pending','Registered occurrence','21000000-0000-4000-8000-000000000002','expense',7500,'Synthetic Market','occurrence note',NULL),
('61000000-0000-4000-8000-000000000002','51000000-0000-4000-8000-000000000002','11000000-0000-4000-8000-000000000001',current_date+7,'skipped','Deleted occurrence','21000000-0000-4000-8000-000000000002','expense',3500,'Old Synthetic Market','deleted occurrence',now()-interval '1 day');
SQL
}

seed_legacy() {
	docker compose --env-file /dev/null exec --no-TTY db psql -X -q -v ON_ERROR_STOP=1 \
		-U pocket_buddy -d "$1" <<SQL
INSERT INTO users (id,email,password_hash,email_verified_at,currency,locale,opening_balance,transaction_entry_default,name)
VALUES ('11000000-0000-4000-8000-000000000002','legacy-shared@example.test','synthetic-legacy-password',now(),'IDR','en',123456,'manual','Legacy demo fixture');
INSERT INTO sessions (id,user_id,token_hash,csrf_hash,expires_at)
VALUES ('12000000-0000-4000-8000-000000000002','11000000-0000-4000-8000-000000000002','$legacy_session_hash','$legacy_csrf_hash',now()+interval '8 hours');
INSERT INTO auth_tokens (id,user_id,token_hash,purpose,expires_at)
VALUES ('13000000-0000-4000-8000-000000000002','11000000-0000-4000-8000-000000000002','$legacy_token_hash','reset',now()+interval '8 hours');
INSERT INTO categories (id,user_id,name,kind,icon,color)
VALUES ('21000000-0000-4000-8000-000000000005','11000000-0000-4000-8000-000000000002','Legacy category','expense','tag','#777777');
INSERT INTO transactions (id,user_id,category_id,kind,amount,transaction_date,merchant,note,description)
VALUES ('31000000-0000-4000-8000-000000000004','11000000-0000-4000-8000-000000000002','21000000-0000-4000-8000-000000000005','expense',1111,current_date,'Legacy fixture','legacy note','Legacy transaction');
INSERT INTO budgets (id,user_id,category_id,amount,period,week_starts_on)
VALUES ('41000000-0000-4000-8000-000000000003','11000000-0000-4000-8000-000000000002','21000000-0000-4000-8000-000000000005',15000,'monthly',NULL);
INSERT INTO recurring_transactions (id,user_id,category_id,kind,amount,merchant,note,frequency,next_occurrence,anchor_date,description)
VALUES ('51000000-0000-4000-8000-000000000003','11000000-0000-4000-8000-000000000002','21000000-0000-4000-8000-000000000005','expense',1000,'Legacy market','legacy recurring','monthly',current_date+7,current_date,'Legacy recurring item');
INSERT INTO recurring_occurrences (id,recurring_transaction_id,user_id,scheduled_date,status,description,category_id,kind,amount,merchant,note)
VALUES ('61000000-0000-4000-8000-000000000003','51000000-0000-4000-8000-000000000003','11000000-0000-4000-8000-000000000002',current_date+7,'pending','Legacy occurrence','21000000-0000-4000-8000-000000000005','expense',1000,'Legacy market','legacy occurrence note');
SQL
}

start_api() {
	local url="$1" port="$2" enabled="$3" mode="$4" legacy_id="$5" expected_email="$6"
	DATABASE_URL="$url" APP_ENV=test WEB_ORIGIN=http://localhost:3000 COOKIE_SECURE=false \
	PUBLIC_REGISTRATION_ENABLED=false DEMO_ENABLED="$enabled" DEMO_MAX_TRANSACTIONS=1 \
	LEGACY_SHARED_DEMO_RETIREMENT="$mode" LEGACY_SHARED_DEMO_USER_ID="$legacy_id" \
	LEGACY_SHARED_DEMO_EXPECTED_EMAIL="$expected_email" MAIL_PROVIDER=mailpit PORT="$port" \
		"$temp_root/api" >"$temp_root/api-$port.log" 2>&1 &
	api_pid=$!
	for _ in {1..60}; do
		if ! kill -0 "$api_pid" 2>/dev/null; then
			cat "$temp_root/api-$port.log" >&2
			return 1
		fi
		if curl --fail --silent "http://127.0.0.1:$port/api/health" >/dev/null; then return 0; fi
		sleep 1
	done
	cat "$temp_root/api-$port.log" >&2
	echo 'local API did not become ready during migration rehearsal' >&2
	return 1
}

stop_api() {
	if [[ -n "$api_pid" ]] && kill -0 "$api_pid" 2>/dev/null; then
		kill -TERM "$api_pid" 2>/dev/null || true
		for _ in {1..20}; do
			if ! kill -0 "$api_pid" 2>/dev/null; then break; fi
			sleep 0.25
		done
		kill -KILL "$api_pid" 2>/dev/null || true
		wait "$api_pid" 2>/dev/null || true
	fi
	api_pid=""
}

query() {
	docker compose --env-file /dev/null exec --no-TTY db psql -X -qAt -v ON_ERROR_STOP=1 \
		-U pocket_buddy -d "$1" -c "$2"
}

assert_true() {
	[[ "$1" == 't' ]] || { echo "$2" >&2; exit 1; }
	echo "PASS $2"
}

registered_integrity() {
	query "$1" "SELECT (account_type='registered' AND currency='USD' AND locale='en' AND opening_balance=98765 AND transaction_entry_default='manual' AND name='Migration Owner' AND deleted_at IS NULL) FROM users WHERE id='11000000-0000-4000-8000-000000000001'" | tr -d '\r\n'
}

registered_data_counts() {
	query "$1" "SELECT (SELECT count(*) FROM sessions WHERE user_id='11000000-0000-4000-8000-000000000001') || '|' || (SELECT count(*) FROM auth_tokens WHERE user_id='11000000-0000-4000-8000-000000000001') || '|' || (SELECT count(*) FROM categories WHERE user_id='11000000-0000-4000-8000-000000000001') || '|' || (SELECT count(*) FROM transactions WHERE user_id='11000000-0000-4000-8000-000000000001') || '|' || (SELECT count(*) FROM budgets WHERE user_id='11000000-0000-4000-8000-000000000001') || '|' || (SELECT count(*) FROM recurring_transactions WHERE user_id='11000000-0000-4000-8000-000000000001') || '|' || (SELECT count(*) FROM recurring_occurrences WHERE user_id='11000000-0000-4000-8000-000000000001')"
}

registered_relationships_valid() {
	query "$1" "SELECT (SELECT count(*) FROM transactions t JOIN categories c ON c.id=t.category_id WHERE t.user_id='11000000-0000-4000-8000-000000000001' AND c.user_id<>'11000000-0000-4000-8000-000000000001')=0 AND (SELECT count(*) FROM budgets b JOIN categories c ON c.id=b.category_id WHERE b.user_id='11000000-0000-4000-8000-000000000001' AND c.user_id<>'11000000-0000-4000-8000-000000000001')=0 AND (SELECT count(*) FROM recurring_transactions r JOIN categories c ON c.id=r.category_id WHERE r.user_id='11000000-0000-4000-8000-000000000001' AND c.user_id<>'11000000-0000-4000-8000-000000000001')=0 AND (SELECT count(*) FROM recurring_occurrences o JOIN recurring_transactions r ON r.id=o.recurring_transaction_id WHERE o.user_id='11000000-0000-4000-8000-000000000001' AND r.user_id<>o.user_id)=0"
}

registered_soft_deleted_rows_valid() {
	query "$1" "SELECT (SELECT count(*) FROM categories WHERE id='21000000-0000-4000-8000-000000000003' AND deleted_at IS NOT NULL)=1 AND (SELECT count(*) FROM transactions WHERE id='31000000-0000-4000-8000-000000000002' AND deleted_at IS NOT NULL AND purge_at IS NOT NULL)=1 AND (SELECT count(*) FROM budgets WHERE id='41000000-0000-4000-8000-000000000002' AND deleted_at IS NOT NULL)=1 AND (SELECT count(*) FROM recurring_transactions WHERE id='51000000-0000-4000-8000-000000000002' AND deleted_at IS NOT NULL)=1 AND (SELECT count(*) FROM recurring_occurrences WHERE id='61000000-0000-4000-8000-000000000002' AND deleted_at IS NOT NULL)=1"
}

echo 'INFO building the revised API once for both migration scenarios'
(cd "$api_dir" && go build -o "$temp_root/api" ./cmd/server)

seed_registered "$required_db"
seed_legacy "$required_db"
baseline_counts="$(registered_data_counts "$required_db")"
[[ "$baseline_counts" == '1|1|3|2|2|2|2' ]] || { echo "unexpected pre-upgrade registered baseline counts: $baseline_counts" >&2; exit 1; }
assert_true "$(registered_relationships_valid "$required_db" | tr -d '\r\n')" 'pre-upgrade registered ownership relationships are valid'
assert_true "$(registered_soft_deleted_rows_valid "$required_db" | tr -d '\r\n')" 'pre-upgrade soft-deleted account records are represented'
echo "PASS v10 pre-upgrade registered integrity snapshot: sessions/auth tokens/categories/transactions/budgets/recurring/occurrences=$baseline_counts"

start_api "$required_url" "$required_port" false required '11000000-0000-4000-8000-000000000002' legacy-shared@example.test
assert_true "$(query "$required_db" "SELECT version=11 AND NOT dirty FROM schema_migrations" | tr -d '\r\n')" 'API startup applied embedded migration 000011 cleanly from production schema version 10'
assert_true "$(registered_integrity "$required_db")" 'ordinary registered account classification and settings survived upgrade'
assert_true "$(registered_relationships_valid "$required_db" | tr -d '\r\n')" 'registered transaction, budget, recurring, and occurrence ownership links survived upgrade'
assert_true "$(registered_soft_deleted_rows_valid "$required_db" | tr -d '\r\n')" 'registered soft-deleted records survived upgrade'
assert_true "$(query "$required_db" "SELECT count(*)=1 FROM sessions WHERE user_id='11000000-0000-4000-8000-000000000001' AND expires_at>now() AND last_activity_at IS NOT NULL" | tr -d '\r\n')" 'registered session survived upgrade and received valid activity state'
assert_true "$(query "$required_db" "SELECT count(*)=1 FROM auth_tokens WHERE user_id='11000000-0000-4000-8000-000000000001' AND purpose='verify'" | tr -d '\r\n')" 'registered authentication token survived upgrade'
assert_true "$(query "$required_db" "SELECT count(*)=1 FROM users WHERE id='11000000-0000-4000-8000-000000000002' AND account_type='retired_demo' AND deleted_at IS NOT NULL AND demo_revoked_at IS NOT NULL AND password_hash='!' AND email_verified_at IS NULL" | tr -d '\r\n')" 'required legacy mode retired only the synthetic verified account'
assert_true "$(query "$required_db" "SELECT count(*)=0 FROM sessions WHERE user_id='11000000-0000-4000-8000-000000000002'" | tr -d '\r\n')" 'legacy session was revoked at startup'
assert_true "$(query "$required_db" "SELECT count(*)=0 FROM auth_tokens WHERE user_id='11000000-0000-4000-8000-000000000002'" | tr -d '\r\n')" 'legacy auth tokens were revoked at startup'
assert_true "$(query "$required_db" "SELECT count(*)=1 FROM transactions WHERE id='31000000-0000-4000-8000-000000000004' AND user_id='11000000-0000-4000-8000-000000000002'" | tr -d '\r\n')" 'legacy financial records remain intact for owner-controlled retention'
assert_true "$(query "$required_db" "SELECT count(*)=1 FROM retired_shared_demo_accounts WHERE user_id='11000000-0000-4000-8000-000000000002'" | tr -d '\r\n')" 'legacy retirement tombstone was recorded'
assert_true "$(query "$required_db" "SELECT count(*)=1 FROM users WHERE id='11000000-0000-4000-8000-000000000003' AND account_type='registered' AND deleted_at IS NOT NULL" | tr -d '\r\n')" 'pre-existing soft-deleted registered account retained its classification and state'
[[ "$(registered_data_counts "$required_db")" == "$baseline_counts" ]] || { echo 'registered baseline counts changed during migration/retirement' >&2; exit 1; }
echo 'PASS registered baseline financial counts and ownership relationships are unchanged'

verify_registered_api() {
	local port="$1" database="$2" base="http://127.0.0.1:$1/api" cookie='pocket_buddy_session=synthetic-registered-session; pocket_buddy_csrf=synthetic-registered-csrf'
	for route in auth/me categories 'transactions?limit=100&page=1' budgets recurring settings; do
		local status response
		response="$temp_root/registered-get.json"
		status="$(curl --silent --output "$response" --write-out '%{http_code}' --header "Cookie: $cookie" "$base/$route")"
		[[ "$status" == '200' ]] || { echo "registered-user GET $route returned HTTP $status: $(cat "$response")" >&2; exit 1; }
	done
	echo 'PASS registered session authenticates and reads transactions, categories, budgets, recurring records, and settings'
	local write_status
	write_status="$(curl --silent --output "$temp_root/registered-write.json" --write-out '%{http_code}' \
		--request POST --header 'Origin: http://localhost:3000' --header 'Content-Type: application/json' \
		--header 'X-CSRF-Token: synthetic-registered-csrf' --header "Cookie: $cookie" \
		--data "{\"description\":\"Migration rehearsal write\",\"kind\":\"expense\",\"amount\":901,\"date\":\"$(date -u +%F)\",\"categoryId\":\"21000000-0000-4000-8000-000000000002\",\"merchant\":\"\",\"note\":\"\"}" \
		"$base/transactions")"
	[[ "$write_status" == '201' ]] || { echo "registered-user transaction write returned HTTP $write_status" >&2; exit 1; }
	write_id="$(python3 - "$temp_root/registered-write.json" <<'PY'
import json, sys
print(json.load(open(sys.argv[1], encoding="utf-8"))["transaction"]["id"])
PY
	)"
	assert_true "$(query "$database" "SELECT count(*)=1 FROM transactions WHERE id='$write_id' AND user_id='11000000-0000-4000-8000-000000000001'" | tr -d '\r\n')" 'registered transaction response corresponds to a persisted account-owned row'
	echo 'PASS registered user can create an account-owned transaction after migration'
}

verify_disabled_demo() {
	local port="$1" base="http://127.0.0.1:$1/api" status body
	body="$temp_root/config-$port.json"
	curl --fail --silent "$base/auth/config" >"$body"
	python3 - "$body" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as handle:
    value = json.load(handle)
assert value["demoEnabled"] is False
assert value["publicRegistrationEnabled"] is False
PY
	status="$(curl --silent --output "$temp_root/demo-disabled-$port.json" --write-out '%{http_code}' \
		--request POST --header 'Origin: http://localhost:3000' "$base/auth/demo")"
	[[ "$status" == '503' ]] || { echo "disabled demo provision returned HTTP $status: $(cat "$temp_root/demo-disabled-$port.json")" >&2; exit 1; }
	python3 - "$temp_root/demo-disabled-$port.json" <<'PY'
import json, sys
with open(sys.argv[1], encoding="utf-8") as handle:
    assert json.load(handle)["code"] == "demo_disabled"
PY
	echo 'PASS demo provisioning is backend-disabled while registration remains disabled'
}

verify_disabled_demo "$required_port"
verify_registered_api "$required_port" "$required_db"
required_write_counts="$(registered_data_counts "$required_db")"
[[ "$required_write_counts" == '1|1|3|3|2|2|2' ]] || { echo "registered write path changed unexpected fixture counts: $required_write_counts; transactions=$(query "$required_db" "SELECT id || ':' || user_id || ':' || description FROM transactions ORDER BY id")" >&2; exit 1; }
echo 'PASS required-mode API preserves migrated registered data after an authenticated financial write'
stop_api
start_api "$required_url" "$required_port" false required '11000000-0000-4000-8000-000000000002' legacy-shared@example.test
assert_true "$(query "$required_db" "SELECT count(*)=1 FROM retired_shared_demo_accounts WHERE user_id='11000000-0000-4000-8000-000000000002' AND (SELECT count(*)=0 FROM sessions WHERE user_id='11000000-0000-4000-8000-000000000002')" | tr -d '\r\n')" 'repeat API startup and required retirement mode are idempotent'
assert_true "$(query "$required_db" "SELECT version=11 AND NOT dirty FROM schema_migrations" | tr -d '\r\n')" 'repeat API startup leaves migration history clean at version 11'
stop_api

seed_registered "$absent_db"
absent_baseline_counts="$(registered_data_counts "$absent_db")"
[[ "$absent_baseline_counts" == '1|1|3|2|2|2|2' ]] || { echo 'unexpected not-present scenario baseline counts' >&2; exit 1; }
start_api "$absent_url" "$absent_port" false not_present '' ''
assert_true "$(registered_integrity "$absent_db")" 'not_present startup preserves the synthetic registered account'
assert_true "$(query "$absent_db" "SELECT count(*)=0 FROM retired_shared_demo_accounts" | tr -d '\r\n')" 'not_present mode does not write a retirement tombstone'
verify_disabled_demo "$absent_port"
verify_registered_api "$absent_port" "$absent_db"
post_write_counts="$(registered_data_counts "$absent_db")"
[[ "$post_write_counts" == '1|1|3|3|2|2|2' ]] || { echo "registered transaction write changed unexpected data counts: $post_write_counts" >&2; exit 1; }
assert_true "$(registered_relationships_valid "$absent_db" | tr -d '\r\n')" 'registered financial ownership links remain valid after demo activity'
echo 'PASS not_present startup leaves registered lifecycle and financial rows unchanged'

assert_true "$(query "$absent_db" "SELECT count(*)=1 FROM demo_limits WHERE singleton AND active_accounts=25 AND transaction_writes=1" | tr -d '\r\n')" 'global and per-account quota configuration exists after upgrade'
assert_true "$(query "$absent_db" "SELECT count(*)=5 FROM (VALUES (to_regclass('public.demo_daily_provisions')), (to_regclass('public.demo_usage')), (to_regclass('public.demo_reset_events')), (to_regclass('public.demo_limits')), (to_regclass('public.retired_shared_demo_accounts'))) AS objects(name) WHERE name IS NOT NULL" | tr -d '\r\n')" 'demo quota and retirement state tables exist after upgrade'
assert_true "$(query "$absent_db" "SELECT count(*)=1 FROM pg_indexes WHERE indexname='users_demo_expiry_idx'" | tr -d '\r\n')" 'demo cleanup index exists after upgrade'
assert_true "$(query "$absent_db" "SELECT count(*)=1 FROM pg_indexes WHERE indexname='demo_reset_events_window_idx'" | tr -d '\r\n')" 'rolling reset-window index exists after upgrade'
assert_true "$(query "$absent_db" "SELECT count(*)=1 FROM pg_constraint WHERE conname='users_demo_lifecycle_check'" | tr -d '\r\n')" 'account lifecycle constraint exists after upgrade'
assert_true "$(query "$absent_db" "SELECT count(*)=10 FROM pg_trigger WHERE NOT tgisinternal AND tgname LIKE 'demo_%'" | tr -d '\r\n')" 'demo quota and mutation serialization triggers exist after upgrade'
if query "$absent_db" "INSERT INTO users (id,email,password_hash,email_verified_at,account_type) VALUES ('11000000-0000-4000-8000-000000000099','invalid-demo@example.test','!',now(),'demo')" >"$temp_root/invalid-demo.log" 2>&1; then
	echo 'demo lifecycle constraint accepted an invalid temporary account' >&2
	exit 1
fi
echo 'PASS invalid demo lifecycle state is rejected by the database constraint'

stop_api
start_api "$absent_url" "$absent_port" true not_present '' ''
config="$(curl --fail --silent "http://127.0.0.1:$absent_port/api/auth/config")"
python3 - "$config" <<'PY'
import json, sys
assert json.loads(sys.argv[1])["demoEnabled"] is True
PY
curl --fail --silent --cookie-jar "$temp_root/demo-cookie.txt" --cookie "$temp_root/demo-cookie.txt" \
	--request POST --header 'Origin: http://localhost:3000' --header 'Content-Type: application/json' \
	--data '{}' "http://127.0.0.1:$absent_port/api/auth/demo" >"$temp_root/demo.json"
demo_id="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1], encoding="utf-8"))["user"]["id"])' "$temp_root/demo.json")"
demo_csrf="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1], encoding="utf-8"))["csrfToken"])' "$temp_root/demo.json")"
demo_category="$(curl --fail --silent --cookie "$temp_root/demo-cookie.txt" "http://127.0.0.1:$absent_port/api/categories" | python3 -c 'import json,sys; print(next(item["id"] for item in json.load(sys.stdin)["categories"] if item["kind"]=="expense"))')"
demo_status="$(curl --silent --output "$temp_root/demo-write.json" --write-out '%{http_code}' --cookie "$temp_root/demo-cookie.txt" \
	--request POST --header 'Origin: http://localhost:3000' --header 'Content-Type: application/json' --header "X-CSRF-Token: $demo_csrf" \
	--data "{\"description\":\"Synthetic demo quota write\",\"kind\":\"expense\",\"amount\":999,\"date\":\"$(date -u +%F)\",\"categoryId\":\"$demo_category\",\"merchant\":\"\",\"note\":\"\"}" \
	"http://127.0.0.1:$absent_port/api/transactions")"
[[ "$demo_status" == '201' ]] || { echo "first demo transaction returned HTTP $demo_status" >&2; exit 1; }
demo_status="$(curl --silent --output "$temp_root/demo-quota.json" --write-out '%{http_code}' --cookie "$temp_root/demo-cookie.txt" \
	--request POST --header 'Origin: http://localhost:3000' --header 'Content-Type: application/json' --header "X-CSRF-Token: $demo_csrf" \
	--data "{\"description\":\"Synthetic demo quota overflow\",\"kind\":\"expense\",\"amount\":1000,\"date\":\"$(date -u +%F)\",\"categoryId\":\"$demo_category\",\"merchant\":\"\",\"note\":\"\"}" \
	"http://127.0.0.1:$absent_port/api/transactions")"
[[ "$demo_status" == '429' ]] || { echo "demo cumulative write quota returned HTTP $demo_status" >&2; exit 1; }
assert_true "$(query "$absent_db" "SELECT count(*)=1 FROM users WHERE id='$demo_id' AND account_type='demo' AND demo_expires_at>now() AND demo_idle_expires_at>now()" | tr -d '\r\n')" 'demo provisioning created an isolated temporary account after controlled local enablement'
[[ "$(registered_data_counts "$absent_db")" == "$post_write_counts" ]] || { echo 'demo provisioning or writes changed registered account records' >&2; exit 1; }
echo 'PASS demo mutations and quota enforcement did not alter the pre-existing registered dataset'

query "$absent_db" "UPDATE users SET demo_expires_at=now()-interval '1 minute',demo_idle_expires_at=now()-interval '1 minute' WHERE id='$demo_id' AND account_type='demo'" >/dev/null
stop_api
start_api "$absent_url" "$absent_port" true not_present '' ''
assert_true "$(query "$absent_db" "SELECT count(*)=0 FROM users WHERE id='$demo_id' AND account_type='demo'" | tr -d '\r\n')" 'startup cleanup safely removed expired demo account after bounded lifecycle expiry'
assert_true "$(query "$absent_db" "SELECT count(*)=0 FROM sessions WHERE user_id='$demo_id'" | tr -d '\r\n')" 'expired demo cleanup removed only its own session'
[[ "$(registered_data_counts "$absent_db")" == "$post_write_counts" ]] || { echo 'demo cleanup changed registered account records' >&2; exit 1; }
echo 'PASS expired-demo cleanup preserved registered data and left both API migration scenarios valid'
