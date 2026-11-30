#!/usr/bin/env bash
# Full local QC gate for the MokiBox demo stack.
# Safe: integration tests use a disposable database (mokibox_test), never
# mokibox_demo. Requires the local compose stack to be running.
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
export PATH="$ROOT/.tools/bin:$PATH"
COMPOSE=(docker compose -f docker-compose.yml -f docker-compose.local.yml)

if [ ! -f .env ]; then
  echo "FATAL: .env not found"
  exit 2
fi
set -a; . ./.env; set +a

PASS=0; FAIL=0; FAILED=()
ok()   { PASS=$((PASS+1)); printf '  PASS  %s\n' "$1"; }
bad()  { FAIL=$((FAIL+1)); FAILED+=("$1"); printf '  FAIL  %s\n' "$1"; }
step() { printf '\n== %s ==\n' "$1"; }

step "gofmt"
fmt_out=$(gofmt -l $(find . -name '*.go' -not -path './.git/*' -not -path './vendor/*'))
if [ -z "$fmt_out" ]; then ok "gofmt"; else bad "gofmt"; printf '%s\n' "$fmt_out"; fi

step "go build / vet / mod verify"
go build ./... && ok "go build" || bad "go build"
go vet ./... && ok "go vet" || bad "go vet"
go mod verify >/dev/null && ok "go mod verify" || bad "go mod verify"

step "staticcheck"
if command -v staticcheck >/dev/null 2>&1; then
  if staticcheck ./... >/tmp/opencode/qc_staticcheck.log 2>&1; then ok "staticcheck"; else
    bad "staticcheck"; head -30 /tmp/opencode/qc_staticcheck.log
  fi
else
  echo "  SKIP  staticcheck not installed"
fi

step "unit tests"
go test ./... -count=1 >/tmp/opencode/qc_test.log 2>&1 && ok "go test ./..." || { bad "go test ./..."; tail -30 /tmp/opencode/qc_test.log; }

step "race tests"
go test -race ./... -count=1 >/tmp/opencode/qc_race.log 2>&1 && ok "go test -race ./..." || { bad "go test -race ./..."; tail -30 /tmp/opencode/qc_race.log; }

step "sqlc drift"
if command -v sqlc >/dev/null 2>&1; then
  find shared/db -name '*.go' -print0 | sort -z | xargs -0 sha256sum > /tmp/opencode/qc_sqlc_before.txt
  (cd sqlc && sqlc generate) >/tmp/opencode/qc_sqlc.log 2>&1
  find shared/db -name '*.go' -print0 | sort -z | xargs -0 sha256sum > /tmp/opencode/qc_sqlc_after.txt
  if diff -q /tmp/opencode/qc_sqlc_before.txt /tmp/opencode/qc_sqlc_after.txt >/dev/null; then
    ok "sqlc generate (no drift)"
  else
    bad "sqlc generate (drift)"; diff /tmp/opencode/qc_sqlc_before.txt /tmp/opencode/qc_sqlc_after.txt | head
  fi
else
  echo "  SKIP  sqlc not installed"
fi

step "integration tests (disposable DB mokibox_test)"
if docker ps --filter name=mokibox-postgres --format '{{.Names}}' | grep -q mokibox-postgres; then
  PGUSER="${POSTGRES_USER:-postgres}"
  docker exec mokibox-postgres psql -U "$PGUSER" -v ON_ERROR_STOP=1 -q \
    -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='mokibox_test' AND pid <> pg_backend_pid();" \
    -c "DROP DATABASE IF EXISTS mokibox_test;" \
    -c "CREATE DATABASE mokibox_test;" >/tmp/opencode/qc_db.log 2>&1
  mig_ok=1
  for f in migrations/*.sql; do
    docker exec -i mokibox-postgres psql -U "$PGUSER" -d mokibox_test -v ON_ERROR_STOP=1 -q < "$f" >>/tmp/opencode/qc_db.log 2>&1 || { mig_ok=0; break; }
  done
  if [ "$mig_ok" = 1 ]; then
    export DATABASE_URL="postgres://tiktok_api:${TIKTOK_API_DB_PASSWORD}@127.0.0.1:55432/mokibox_test?sslmode=disable"
    if go test -tags=integration ./shared/db ./api-gateway ./api-gateway/handlers -count=1 >/tmp/opencode/qc_integration.log 2>&1; then
      ok "integration tests"
    else
      bad "integration tests"; tail -30 /tmp/opencode/qc_integration.log
    fi
  else
    bad "integration DB migration"; tail -20 /tmp/opencode/qc_db.log
  fi
else
  echo "  SKIP  mokibox-postgres not running"
fi

step "swagger lint"
if command -v npx >/dev/null 2>&1; then
  if npx --yes @redocly/cli@latest lint api-gateway/docs/swagger.json >/tmp/opencode/qc_redocly.log 2>&1; then
    ok "redocly lint (0 error)"
  else
    bad "redocly lint"; tail -30 /tmp/opencode/qc_redocly.log
  fi
else
  echo "  SKIP  npx not installed"
fi

step "compose + nginx"
if "${COMPOSE[@]}" config -q; then ok "docker compose config"; else bad "docker compose config"; fi
if docker ps --filter name=mokibox-nginx --format '{{.Names}}' | grep -q mokibox-nginx; then
  if docker exec mokibox-nginx nginx -t >/tmp/opencode/qc_nginx.log 2>&1; then ok "nginx -t"; else bad "nginx -t"; tail -10 /tmp/opencode/qc_nginx.log; fi
else
  echo "  SKIP  mokibox-nginx not running"
fi

printf '\n=============================================\n'
printf 'LOCAL QC: %d PASS, %d FAIL\n' "$PASS" "$FAIL"
if [ "$FAIL" -ne 0 ]; then
  printf 'Failed: %s\n' "${FAILED[*]}"
  exit 1
fi
echo "ALL LOCAL QC CHECKS PASSED"
