#!/usr/bin/env bash
# Cek cepat kesiapan demo lokal (tanpa sudo, tanpa mengubah apa pun).
# Pemakaian: bash scripts/local/check.sh
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"
CA="deploy/local/certs/ca/rootCA.pem"
PASS=0; FAIL=0; WARN=0
ok()   { PASS=$((PASS+1)); printf '  [OK]    %s\n' "$1"; }
bad()  { FAIL=$((FAIL+1)); printf '  [GAGAL] %s\n' "$1"; }
warn() { WARN=$((WARN+1)); printf '  [CATAT] %s\n' "$1"; }

echo "=============================================="
echo " CEK KESIAPAN DEMO LOKAL MOKIBOX"
echo "=============================================="

echo
echo "-- 1. Domain diarahkan ke komputer ini (/etc/hosts) --"
if grep -q 'mokibox-local-demo' /etc/hosts 2>/dev/null; then
  ok "entri lokal sudah ada di /etc/hosts"
  for d in api.mokibox.my.id auth.mokibox.my.id chat.mokibox.my.id live.mokibox.my.id minio.mokibox.my.id; do
    ip=$(getent hosts "$d" | awk '{print $1; exit}')
    if [ "$ip" = "127.0.0.1" ] || [ "$ip" = "::1" ]; then ok "$d -> $ip"; else bad "$d -> ${ip:-tidak resolve} (harus 127.0.0.1)"; fi
  done
else
  warn "belum dijalankan: sudo bash scripts/local/hosts.sh add"
fi

echo
echo "-- 2. Sertifikat lokal --"
if [ -f "$CA" ]; then ok "file CA ada: $CA"; else bad "CA tidak ditemukan: $CA"; fi
served=$(mktemp)
if echo | openssl s_client -connect 127.0.0.1:443 -servername api.mokibox.my.id 2>/dev/null | openssl x509 -out "$served" 2>/dev/null; then
  if openssl verify -CAfile "$CA" "$served" >/dev/null 2>&1; then
    ok "sertifikat server cocok dengan CA proyek"
  else
    bad "sertifikat server TIDAK cocok dengan CA proyek (regenerasi cert)"
  fi
else
  bad "tidak bisa membaca sertifikat server di 127.0.0.1:443"
fi
rm -f "$served"

echo
echo "-- 2b. Kepercayaan browser (Firefox/Chrome) --"
if command -v certutil >/dev/null 2>&1; then
  trusted=0; checked=0
  shopt -s nullglob
  for profile in "$HOME"/.mozilla/firefox/*.*/ "$HOME"/.pki/nssdb/ "$HOME"/snap/firefox/common/.mozilla/firefox/*.*/; do
    [ -f "${profile%/}/cert9.db" ] || continue
    checked=$((checked+1))
    if certutil -L -d "sql:${profile%/}" -n "MokiBox Local Demo CA" >/dev/null 2>&1; then
      trusted=$((trusted+1))
    fi
  done
  if [ "$checked" -eq 0 ]; then
    warn "belum ada profil browser NSS; buka browser sekali lalu ulangi"
  elif [ "$trusted" -gt 0 ]; then
    ok "CA demo dipercaya di $trusted dari $checked profil browser"
  else
    bad "CA demo belum diimpor ke browser — jalankan: bash scripts/local/trust-ca.sh"
  fi
else
  warn "certutil belum ada; jalankan: bash scripts/local/trust-ca.sh"
fi

echo
echo "-- 3. Layanan Docker --"
COMPOSE=(docker compose -f docker-compose.yml -f docker-compose.local.yml)
for svc in mokibox-api-gateway mokibox-nginx mokibox-postgres mokibox-mediamtx mokibox-tuwunel mokibox-element; do
  st=$(docker inspect -f '{{.State.Status}}' "$svc" 2>/dev/null || echo missing)
  if [ "$st" = "running" ]; then ok "$svc berjalan"; else bad "$svc status: $st"; fi
done
if docker ps --format '{{.Names}}' | grep -qE '^zitadel(-demo)?-zitadel-api-1$'; then ok "zitadel berjalan"; else bad "zitadel tidak berjalan"; fi

echo
echo "-- 4. Endpoint HTTPS (langsung ke 127.0.0.1) --"
C=(curl -s -o /dev/null -w '%{http_code}' --cacert "$CA")
code=$("${C[@]}" --resolve api.mokibox.my.id:443:127.0.0.1 https://api.mokibox.my.id/healthz)
[ "$code" = "200" ] && ok "API gateway /healthz (200)" || bad "API gateway /healthz (HTTP $code)"
code=$("${C[@]}" --resolve auth.mokibox.my.id:443:127.0.0.1 https://auth.mokibox.my.id/.well-known/openid-configuration)
[ "$code" = "200" ] && ok "Zitadel OIDC (200)" || bad "Zitadel OIDC (HTTP $code)"
code=$("${C[@]}" --resolve chat.mokibox.my.id:443:127.0.0.1 https://chat.mokibox.my.id/_matrix/client/versions)
[ "$code" = "200" ] && ok "Matrix/Tuwunel (200)" || bad "Matrix/Tuwunel (HTTP $code)"
code=$("${C[@]}" --resolve chat.mokibox.my.id:443:127.0.0.1 https://chat.mokibox.my.id/)
[ "$code" = "200" ] && ok "Element chat UI (200)" || bad "Element chat UI (HTTP $code)"
code=$("${C[@]}" --resolve chat.mokibox.my.id:443:127.0.0.1 https://chat.mokibox.my.id/config.json)
[ "$code" = "200" ] && ok "Element config.json (200)" || bad "Element config.json (HTTP $code)"
code=$("${C[@]}" --resolve live.mokibox.my.id:443:127.0.0.1 https://live.mokibox.my.id/hls/does-not-exist/index.m3u8)
[ "$code" = "404" ] && ok "MediaMTX HLS merespons (404 untuk path kosong = normal)" || warn "MediaMTX HLS (HTTP $code)"
code=$("${C[@]}" --resolve live.mokibox.my.id:443:127.0.0.1 'https://live.mokibox.my.id/playback/list?path=does-not-exist')
[ "$code" = "400" ] || [ "$code" = "200" ]
if [ "$code" = "400" ] || [ "$code" = "200" ]; then ok "MediaMTX replay/playback aktif (HTTP $code untuk path kosong)"; else bad "MediaMTX replay/playback (HTTP $code)"; fi

echo
echo "-- 5. Halaman demo & Swagger --"
for p in /demo/ /demo/live.html /demo/shop.html /demo/chat.html /demo/matrix-room.json /demo/auth.js /demo/hls.min.js /demo/callback.html /api/docs/; do
  code=$("${C[@]}" --resolve api.mokibox.my.id:443:127.0.0.1 "https://api.mokibox.my.id$p")
  [ "$code" = "200" ] && ok "$p (200)" || bad "$p (HTTP $code)"
done
spec=$(curl -s --cacert "$CA" --resolve api.mokibox.my.id:443:127.0.0.1 https://api.mokibox.my.id/api/docs/swagger.json)
mp=$(printf '%s' "$spec" | python3 -c "import sys,json;d=json.load(sys.stdin);print(sum(1 for p in d['paths'] if 'marketplace' in p))" 2>/dev/null || echo 0)
[ "${mp:-0}" -ge 16 ] && ok "Swagger memuat $mp path marketplace" || bad "Swagger marketplace path: ${mp:-0} (harus >=16)"

echo
echo "-- 6. Data demo --"
DEMO_DB="${DEMO_DB:-$(grep -E '^POSTGRES_DB=' .env 2>/dev/null | cut -d= -f2)}"
DEMO_DB="${DEMO_DB:-mokibox_demo}"
if docker exec mokibox-postgres psql -U postgres -d "$DEMO_DB" -Atc "SELECT count(*) FROM marketplace_listings WHERE status='active';" >/tmp/mb_check_db 2>/dev/null; then
  n=$(cat /tmp/mb_check_db)
  [ "$n" -ge 1 ] && ok "listing aktif di DB demo: $n" || warn "belum ada listing aktif (buat lewat halaman Shop)"
else
  warn "tidak bisa membaca DB demo '$DEMO_DB' (mokibox-postgres tidak berjalan? set DEMO_DB=...)"
fi

echo
echo "=============================================="
printf ' HASIL: %d OK, %d GAGAL, %d CATATAN\n' "$PASS" "$FAIL" "$WARN"
if [ "$FAIL" -eq 0 ]; then
  echo " STATUS: SIAP DEMO"
  echo " Buka: https://api.mokibox.my.id/demo/"
else
  echo " STATUS: ADA MASALAH — lihat baris [GAGAL] di atas"
  echo " Panduan: DEMO-LOKAL.md bagian 7 (Jika ada masalah)"
fi
echo "=============================================="
[ "$FAIL" -eq 0 ]
