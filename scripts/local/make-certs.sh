#!/bin/bash
# Buat CA proyek + sertifikat TLS lokal untuk demo (mkcert).
# Hasil: deploy/local/certs/{local.pem,local-key.pem,ca/rootCA.pem}
# Folder ini di-ignore git. Jangan dipakai di VPS/produksi.
#   bash scripts/local/make-certs.sh
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
OUT="$ROOT/deploy/local/certs"
command -v mkcert >/dev/null || { echo "mkcert belum terpasang (https://github.com/FiloSottile/mkcert)"; exit 1; }
if [ -f "$OUT/local.pem" ] && [ "${FORCE:-0}" != "1" ]; then
  echo "Sertifikat sudah ada di $OUT (FORCE=1 untuk membuat ulang; CA baru perlu trust-ca.sh lagi)."
  exit 0
fi
mkdir -p "$OUT/ca"
CAROOT="$OUT/ca" mkcert -cert-file "$OUT/local.pem" -key-file "$OUT/local-key.pem" \
  api.mokibox.my.id auth.mokibox.my.id chat.mokibox.my.id live.mokibox.my.id \
  minio.mokibox.my.id localhost 127.0.0.1 ::1
# nginx di container berjalan non-root: kunci harus terbaca (khusus demo lokal).
chmod 755 "$OUT" "$OUT/ca"; chmod 644 "$OUT/local.pem" "$OUT/local-key.pem"
echo "OK. Lanjut: bash scripts/local/trust-ca.sh (tutup Firefox dulu)."
