#!/usr/bin/env bash
# Percayakan CA demo lokal ke Firefox/Chrome di komputer ini.
# Pakai: tutup Firefox dulu, lalu:
#   bash scripts/local/trust-ca.sh
# Script butuh sudo hanya untuk memasang `certutil` (libnss3-tools) bila belum ada.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CA="$ROOT/deploy/local/certs/ca/rootCA.pem"
NAME="MokiBox Local Demo CA"

if [ ! -f "$CA" ]; then
  echo "FATAL: CA tidak ditemukan di $CA"
  exit 1
fi

if pgrep -x firefox >/dev/null 2>&1; then
  echo "Firefox masih terbuka. Tutup SEMUA jendela Firefox dulu, lalu jalankan lagi:"
  echo "  bash scripts/local/trust-ca.sh"
  exit 1
fi

if ! command -v certutil >/dev/null 2>&1; then
  echo "Memasang libnss3-tools (certutil) — masukkan kata sandi sudo bila diminta..."
  sudo apt-get update -qq
  sudo apt-get install -y libnss3-tools
fi

import_db() {
  local db="$1" label="$2"
  if [ ! -f "$db/cert9.db" ] && [ ! -f "$db/cert8.db" ]; then
    return 0
  fi
  # Hapus entri lama bernama sama agar tidak menumpuk, lalu impor.
  certutil -d "sql:$db" -D -n "$NAME" >/dev/null 2>&1 || true
  if certutil -d "sql:$db" -A -t "C,," -n "$NAME" -i "$CA" >/dev/null 2>&1; then
    echo "  [OK] $label ($db)"
  else
    echo "  [GAGAL] $label ($db)"
    return 1
  fi
}

echo "Mengimpor CA demo ke penyimpanan sertifikat browser..."
found=0
shopt -s nullglob
for profile in "$HOME"/.mozilla/firefox/*.*/ "$HOME"/snap/firefox/common/.mozilla/firefox/*.*/; do
  if [ -f "$profile/cert9.db" ]; then
    found=1
    import_db "${profile%/}" "Firefox $(basename "$profile")" || true
  fi
done

# Chrome/Chromium memakai NSS DB sendiri.
mkdir -p "$HOME/.pki/nssdb"
if [ ! -f "$HOME/.pki/nssdb/cert9.db" ]; then
  certutil -d "sql:$HOME/.pki/nssdb" -N --empty-password >/dev/null 2>&1 || true
fi
if [ -f "$HOME/.pki/nssdb/cert9.db" ]; then
  found=1
  import_db "$HOME/.pki/nssdb" "Chrome/Chromium" || true
fi

# Trust store sistem (berguna untuk curl/Chromium yang membaca store sistem).
if [ -d /usr/local/share/ca-certificates ]; then
  sudo cp "$CA" /usr/local/share/ca-certificates/mokibox-local-demo.crt
  sudo update-ca-certificates >/dev/null 2>&1 || true
  echo "  [OK] trust store sistem"
fi

if [ "$found" = 0 ]; then
  echo "Tidak menemukan profil Firefox/Chrome. Buka browser sekali, lalu jalankan lagi."
  exit 1
fi

echo
echo "SELESAI. Buka lagi Firefox, lalu buka: https://api.mokibox.my.id/demo/"
echo "Cek cepat: bash scripts/local/check.sh"
