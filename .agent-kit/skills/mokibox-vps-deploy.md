---
name: mokibox-vps-deploy
description: "Use BEFORE any deploy/redeploy/ops on the MokiBox VPS (mokibox-vps, aaPanel edge, multi-tenant). Concrete runbook + hard rules; complements the generic vps-prod-deploy skill."
---

# MokiBox VPS Deploy Runbook

Runbook **spesifik MokiBox** untuk deploy ulang/ops di VPS. Skill umum
(`vps-prod-deploy.md`) menjelaskan prinsip; file ini berisi perintah, fakta
lingkungan, dan jebakan nyata yang pernah terjadi. **Baca penuh sebelum
menyentuh VPS.** Kalau fakta di sini berbeda dengan kenyataan, verifikasi dulu
lalu perbaiki dokumen ini lewat PR.

> VPS ini **staging**, tetapi host-nya **multi-tenant (19+ container tenant
> lain)**. Aturan keselamatan tenant tetap berlaku penuh.

## 0. Fakta lingkungan (verifikasi cepat sebelum mulai)

| Hal | Nilai |
|---|---|
| Akses | `ssh mokibox-vps` (alias, root). Abaikan banner "post-quantum". |
| Repo di VPS | `/www/wwwroot/mokibox`, branch **`main`**, harus **bersih** (`git status --short` kosong) |
| Edge TLS | **aaPanel nginx host** (:80/:443). Container `mokibox-nginx` **TIDAK boleh jalan** di VPS |
| vhost | `/www/server/panel/vhost/nginx/<domain>.conf`; cert `/www/server/panel/vhost/cert/<domain>/` |
| Container MokiBox di VPS | `mokibox-api-gateway`, `-transcoder-worker`, `-postgres`, `-redis`, `-tuwunel`, `-element`, `-mediamtx` (+ Zitadel project terpisah) |
| DB | nama `tiktok`, user `postgres`; role aplikasi `tiktok_api`, `tiktok_worker` |
| Port loopback (proxy aaPanel) | gateway `8180`, Zitadel `8181`, element `8182`, tuwunel `8183`, HLS `8184`, WHEP `8185`, playback `8186` |
| RTMP | host port **11935** (`LIVE_RTMP_PORT`), BUKAN 1935 (dipakai tenant lain); UDP 8189 (ICE), 8890 (SRT) |
| Go di VPS | **tidak ada**. Tool Go (backfill, dll) dijalankan sebagai binary hasil cross-compile (lihat §5) |
| Backup | `/root/mokibox-backups/<tanggal>-<topik>/` (mode 600) |

## 1. Aturan keras (jangan dilanggar)

1. **Compose di VPS SELALU tiga `-f`**:
   ```bash
   C="docker compose -f docker-compose.yml -f docker-compose.override.yml -f docker-compose.ports.yml"
   ```
   Tanpa `ports.yml` container tidak punya port loopback (aaPanel → 502).
2. **Jangan pernah `up -d` polos / `make up` / `docker compose down`/`down -v`**.
   `make up` memakai dua file (tanpa override) dan menyalakan **semua** service
   termasuk `nginx` yang mengikat :80/:443 milik aaPanel. Selalu per service:
   `$C up -d --no-deps <service>`.
3. **Snapshot tenant sebelum & sesudah**: `docker ps --format '{{.Names}} {{.Status}}' | sort`
   disimpan ke file; diff **nama** container harus kosong, kecuali service yang
   memang Anda recreate (hanya uptime-nya yang boleh beda).
4. Jangan sentuh container/vhost/port tenant lain; jangan ubah swap/sysctl host.
5. **Merge = keputusan manusia.** Perubahan infra (compose, nginx, cert) lewat
   branch + PR ke `main`; VPS hanya `git merge --ff-only origin/main`. Jangan
   edit compose langsung di VPS (drift; pernah terjadi dan harus dibersihkan).
6. **Backup sebelum migrasi/perubahan data.** `pg_dump -Fc` (lihat §3).
7. **Tidak ada secret di chat/transcript.** Verifikasi `.env` dengan *shape*
   (`grep -c`, `awk '{print length($2)}'`), bukan isi.
8. Selalu tambahkan `</dev/null` pada `ssh`/`docker exec`/`gh` non-interaktif
   agar tidak menggantung menunggu stdin.

## 2. Jebakan yang pernah terjadi

| Jebakan | Gejala | Cara benar |
|---|---|---|
| **`.env` tanpa newline akhir** | `echo "X=1" >> .env` menempel di ujung baris terakhir dan merusak secret (terjadi pada `ZITADEL_CHAT_CLIENT_SECRET`) | Cek `tail -c1 .env \| od -c`; tambah `\n` dulu, atau gunakan `sed -i` pada baris yang ada. Backup `.env` ke folder backup (600) sebelum edit. |
| **Env tidak sampai container** | `api-gateway` tidak punya `env_file`; variabel di `.env` hanya terbaca bila dideklarasikan di `environment:` compose | Setiap env baru: tambahkan `NAMA: ${NAMA:-default}` di `docker-compose.yml` lewat PR. Cek: `$C config \| grep NAMA`. |
| **Env di-cache saat container dibuat** | Edit `.env` tidak berefek | Recreate: `$C up -d --no-deps <svc>` (bukan `restart`). Image distroless: tidak ada `env`/`sh`, verifikasi lewat `$C config` atau perilaku endpoint. |
| **Tes dari laptop kena demo lokal** | `/etc/hosts` laptop memetakan `*.mokibox.my.id` ke `127.0.0.1`/`::1` → hasil tes bukan dari VPS | Selalu `curl --resolve api.mokibox.my.id:443:43.157.227.130 https://api.mokibox.my.id/...` |
| **Cek terlalu cepat setelah recreate** | 404/connection refused 5–10 dtk pertama | Tunggu ~10–15 dtk, ulangi `/healthz` |
| **Quote env OIDC Tuwunel** | Tuwunel menganggap client id angka sebagai integer | Nilai `TUWUNEL_IDENTITY_PROVIDER__0__*` memakai kutip tertanam `'"${VAR}"'` (sudah di compose) |
| **Vhost `live` dikelola manual** | Auto-deploy SSL aaPanel gagal pada vhost proxy-only; cert dari acme.sh | Edit hanya setelah `cp` backup bertanggal; `nginx -t` sebelum reload; perpanjangan cert dipantau manual (~Feb 2027) |
| **Port tenant bentrok** | 1935 dan `127.0.0.1:8888` dipakai `hl-backend-mediamtx-1` | Pakai port MokiBox di tabel §0; cek `ss -tlnp` sebelum menambah port |
| **Migrasi tidak idempoten** | 009–015, 017, 018 gagal bila dijalankan ulang | Jangan jalankan ulang; 016 dan 019 aman diulang. Selalu cek `to_regclass()` / status dulu. |
| **Mengikuti `VPS-CHECKLIST.md` untuk redeploy** | Itu untuk provisioning awal; perintahnya (`make up`) berbahaya di VPS yang sudah berjalan | Gunakan runbook ini untuk update rutin |

## 3. Prosedur: deploy update kode (kasus paling umum)

```bash
# 0. Pre-flight
ssh mokibox-vps 'cd /www/wwwroot/mokibox && git status --short && git log --oneline -1 && df -h / | tail -1' </dev/null
ssh mokibox-vps "docker ps --format '{{.Names}} {{.Status}}' | sort > /root/before-deploy.txt" </dev/null

# 1. Pastikan yang akan di-deploy sudah merged ke main & CI hijau (lokal)
gh pr view <N> --json state,mergeStateStatus --jq '"\(.state) \(.mergeStateStatus)"'

# 2. (jika ada migrasi/perubahan data) backup dulu
ssh mokibox-vps 'mkdir -p /root/mokibox-backups/$(date +%Y%m%d)-<topik> && docker exec mokibox-postgres pg_dump -U postgres -d tiktok -Fc > /root/mokibox-backups/$(date +%Y%m%d)-<topik>/tiktok.dump && chmod 600 /root/mokibox-backups/$(date +%Y%m%d)-<topik>/tiktok.dump' </dev/null

# 3. Tarik kode (hanya fast-forward)
ssh mokibox-vps 'cd /www/wwwroot/mokibox && git fetch -q origin && git merge --ff-only origin/main && git log --oneline -1' </dev/null

# 4. Migrasi baru (urut, sekali, hanya yang belum terpasang; lihat tabel jebakan)
ssh mokibox-vps 'cd /www/wwwroot/mokibox && docker exec -i mokibox-postgres psql -U postgres -d tiktok -v ON_ERROR_STOP=1 -q < migrations/0NN_xxx.sql' </dev/null

# 5. Build & recreate HANYA service yang berubah
ssh mokibox-vps 'cd /www/wwwroot/mokibox && C="docker compose -f docker-compose.yml -f docker-compose.override.yml -f docker-compose.ports.yml" && $C build api-gateway && $C up -d --no-deps api-gateway' </dev/null
#    worker: ganti api-gateway -> transcoder-worker (urutan jika ada migrasi: migrasi -> worker -> gateway)

# 6. Verifikasi + diff tenant
sleep 15
ssh mokibox-vps 'curl -s -o /dev/null -w "healthz=%{http_code}\n" 127.0.0.1:8180/healthz; docker ps --format "{{.Names}} {{.Status}}" | sort | sed "s/ Up .*//" | diff - <(sed "s/ Up .*//" /root/before-deploy.txt) && echo TENANTS_SAME' </dev/null
curl -s --resolve api.mokibox.my.id:443:43.157.227.130 https://api.mokibox.my.id/healthz
```

Build berjalan di VPS (gunakan `nohup ... &` + poll log bila diperkirakan
>5 menit; sesi SSH/MCP dapat timeout).

**Rollback aplikasi:** `git checkout <commit-sebelumnya>` di VPS (detached,
sementara) → build + recreate service yang sama → verifikasi → laporkan, lalu
kembalikan ke `main` setelah perbaikan di-merge. **Jangan hapus volume.** Data
dikembalikan dari dump hanya atas keputusan manusia.

## 4. Prosedur: ubah konfigurasi/env

1. Kalau variabel baru: PR ke `docker-compose.yml` (`environment:` + default) dan
   `.env.example`. Merge. `ff-only` di VPS.
2. Edit `.env` di VPS dengan aman:
   ```bash
   ssh mokibox-vps 'cd /www/wwwroot/mokibox && cp -p .env /root/mokibox-backups/<folder>/env.before && tail -c1 .env | od -c | head -1'
   # jika karakter terakhir bukan \n: tambahkan newline dulu (printf "\n" >> .env), baru tulis baris
   # ubah baris yang ada: sed -i 's/^NAMA=.*/NAMA=nilai/' .env
   ```
3. Verifikasi bentuk: `grep -c '^NAMA=' .env` dan panjang secret terkait tidak berubah.
4. Recreate service terkait (§3 langkah 5), cek `$C config | grep NAMA`.

## 5. Prosedur: menjalankan tool Go di VPS (mis. backfill)

VPS tidak punya Go. Cross-compile di laptop, kirim, jalankan dalam container
sementara di network aplikasi:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o <scratchpad>/tool ./scripts/<nama>
scp <scratchpad>/tool mokibox-vps:/root/mokibox-backups/<folder>/tool
ssh mokibox-vps 'cd /www/wwwroot/mokibox && set -a && . ./.env; set +a; \
  docker run --rm --network mokibox_backend -e DATABASE_URL \
  -v /root/mokibox-backups/<folder>/tool:/b:ro alpine:latest /b -dry-run' </dev/null
```
Selalu **dry-run dulu**, lalu run nyata, lalu run kedua (harus 0 perubahan).

## 6. Perubahan edge (aaPanel vhost, cert)

- Backup bertanggal dulu: `cp x.conf x.conf.bak-before-<apa>-<tanggal>`.
- Hanya **tambah** file baru untuk domain baru; jangan edit vhost tenant lain.
- `nginx -t` wajib sebelum `nginx -s reload` (aaPanel: `/www/server/nginx/sbin/nginx`).
- Domain MokiBox: `api`, `auth`, `chat`, `live` (`.mokibox.my.id`). TLS pakai
  Let's Encrypt; ACME `/.well-known/` harus dilayani dari webroot, bukan
  di-proxy ke aplikasi.
- Cloudflare di depan domain (bila dipakai): SSL mode **Full (strict)**.

## 7. Verifikasi pasca-deploy (urut)

1. `https://api.mokibox.my.id/healthz` = 200 (`--resolve` ke IP VPS dari laptop).
2. `/api/docs/swagger.json` memuat fitur baru; `/api/docs/` = 200.
3. Endpoint fitur baru: kasus sukses + kasus negatif (400/401/404) sesuai kontrak.
4. `docker logs --since 10m mokibox-api-gateway` dan worker: tanpa error izin/DB.
5. Diff tenant kosong; `docker stats --no-stream` masih dalam anggaran.
6. Chat/Live (bila disentuh): ikuti `VPS-CHECKLIST.md` §5–§7.
7. Catat di `HANDOFF.md` (commit VPS, migrasi terpasang, flag, gotcha baru) lewat PR.

## 8. Laporan akhir (wajib, ringkas)

Commit di VPS, apa yang di-recreate, hasil diff tenant, hasil verifikasi per
langkah §7, backup yang dibuat (path), dan hal yang **tidak** diuji.
Jangan menyertakan secret. Hal yang dilewati harus disebut jelas.
