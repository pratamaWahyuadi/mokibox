# Checklist Upload ke VPS (untuk teman/reviewer)

Dokumen ini hanya panduan. **Jangan jalankan `docker-compose.local.yml` di VPS.**
Stack lokal sudah lolos QC: 14 PASS, 0 FAIL; 34 OK demo; 0 vulnerability;
E2E Live + Replay, Shop, dan Chat berhasil.

## 1. Siapkan DNS, TLS, dan firewall

Arahkan DNS berikut ke IP VPS:

- `api.mokibox.my.id`
- `auth.mokibox.my.id`
- `chat.mokibox.my.id`
- `live.mokibox.my.id`

Siapkan sertifikat TLS pada path yang dipakai `deploy/nginx/default.conf`.
Buka firewall:

- `80/tcp`, `443/tcp` — HTTP/HTTPS
- `11935/tcp` — RTMP ingest (`LIVE_RTMP_PORT`; bukan 1935 karena sudah dipakai tenant lain di VPS)
- `8189/udp` — WebRTC ICE
- `8890/udp` — SRT

Jangan expose PostgreSQL/Redis/MediaMTX API ke internet.

## 2. Isi `.env` production

Mulai dari `.env.example`, lalu isi semua `change-me-*` dan `replace-with-*`.
Wajib benar:

```dotenv
API_BASE_URL=https://api.mokibox.my.id
DM_E2EE_ENABLED=true
MARKETPLACE_ENABLED=true
LIVE_ENABLED=true
LIVE_RTMP_HOST=live.mokibox.my.id
LIVE_PUBLIC_URL=https://live.mokibox.my.id
TUWUNEL_SERVER_NAME=chat.mokibox.my.id
TUWUNEL_PUBLIC_URL=https://chat.mokibox.my.id
# Live chat (Centrifugo v6). Semua secret harus diisi sebelum compose up.
LIVE_CHAT_ENABLED=true
CENTRIFUGO_API_URL=http://centrifugo:8001
CENTRIFUGO_WS_URL=wss://api.mokibox.my.id/centrifugo/connection/websocket
CENTRIFUGO_API_KEY=<openssl rand -hex 32>
CENTRIFUGO_TOKEN_SECRET=<openssl rand -hex 32>
CENTRIFUGO_REDIS_PASSWORD=<openssl rand -hex 24>
CENTRIFUGO_ALLOWED_ORIGINS="https://mokibox.my.id https://www.mokibox.my.id https://api.mokibox.my.id"
CENTRIFUGO_CONNECTION_LIMIT=10
CENTRIFUGO_CLIENT_CONNECTION_LIMIT=200
LIVE_CHAT_RETENTION=168h
# Wajib agar `make up` ikut menyalakan profile live-chat (Centrifugo + Redis).
COMPOSE_PROFILES=live-chat
```

`CENTRIFUGO_API_KEY` dan `CENTRIFUGO_TOKEN_SECRET` dipakai gateway dan
Centrifugo sekaligus, jadi jangan diubah hanya di satu tempat. Redis chat
(`redis-centrifugo`) terpisah dari Redis aplikasi/Asynq. `CENTRIFUGO_CONNECTION_LIMIT`
adalah batas per user; `CENTRIFUGO_CLIENT_CONNECTION_LIMIT` membatasi total
koneksi node untuk menahan tamu yang merotasi `guest_id`. Pasang juga
`limit_conn` per IP di location `/centrifugo/` sesuai `HANDOFF.md`.

Gunakan secret acak untuk database, Redis, `MEDIA_TOKEN_SECRET`, dan
`LIVE_AUTH_SECRET` (`openssl rand -hex 32`). Jangan memakai `.env` lokal atau
credential demo. `ZITADEL_SPA_CLIENT_ID` diperlukan agar tombol Authorize di
Swagger bekerja.

## 3. Zitadel dan migrasi

Zitadel berjalan di compose project terpisah. Setelah Zitadel sehat:

```bash
bash scripts/zitadel-provision-prod.sh
```

Script membuat/mencocokkan app web, SPA (termasuk redirect Swagger), API,
chat Tuwunel, serta execution `user.deactivated` dan `user.removed`.
Callback chat harus:

```text
https://chat.mokibox.my.id/_matrix/client/unstable/login/sso/callback/<ZITADEL_CHAT_CLIENT_ID>
```

Terapkan seluruh migrasi secara berurutan pada database production **setelah
backup**. Migrasi `009–011` (DM), `012–016` (Marketplace), `017` (Live), dan
`023_live_chat.sql` wajib ada sebelum fitur diaktifkan. `023` membuat
`live_chat_messages`/`live_chat_bans`; terapkan **sebelum recreate gateway**,
bukan hanya sebelum menyalakan `LIVE_CHAT_ENABLED=true`. Jalur hapus akun dan
webhook `user.removed` menyentuh tabel `live_chat_*` meskipun flag chat OFF,
jadi tanpa migrasi 023 keduanya bisa gagal 500.

Hashtag memakai migrasi **`019_hashtags.sql`** (forward-only, `IF NOT EXISTS`
sehingga aman dijalankan ulang). Setelah migrasi, jalankan
`make backfill-hashtags` untuk mengisi link dari deskripsi video lama, lalu
set `HASHTAGS_ENABLED=true` dan recreate gateway. Tanpa backfill, only video
baru yang akan muncul di halaman hashtag. Migrasi 019 **tidak boleh**
dicampur dengan migrasi 009–018 yang belum terpasang.

## 4. Start production-safe

> **Dokumen ini untuk provisioning awal.** Untuk update/redeploy di VPS yang sudah
> berjalan (multi-tenant, edge aaPanel), JANGAN pakai `make up`: ikuti
> `.agent-kit/skills/mokibox-vps-deploy.md` (tiga `-f`, per-service `--no-deps`).

```bash
make up
```

`make up` memakai `docker-compose.yml` + `docker-compose.ports.yml` secara
eksplisit, sehingga `docker-compose.override.yml` lokal tidak ikut termuat.
Service `redis-centrifugo` dan `centrifugo` berada di profile `live-chat`;
pastikan `COMPOSE_PROFILES=live-chat` ada di `.env` (atau tambahkan
`--profile live-chat` pada perintah compose) bila live chat diaktifkan, kalau
tidak kedua container itu tidak ikut start. Untuk pemeriksaan konfigurasi tanpa
menjalankan container:

```bash
docker compose -f docker-compose.yml -f docker-compose.ports.yml --profile live-chat config -q
```

Jangan pernah memakai `down -v` pada database production.

## 5. Verifikasi HTTP dan Swagger

```bash
curl https://api.mokibox.my.id/healthz
curl https://api.mokibox.my.id/api/docs/config.json
curl https://chat.mokibox.my.id/_matrix/client/versions
curl -I https://api.mokibox.my.id/demo/
curl https://chat.mokibox.my.id/config.json
```

Hasil `/healthz` harus `{"status":"ok"}`. `api/docs/config.json` harus berisi SPA
client ID production, bukan client ID laptop lokal. `chat.../config.json`
harus berisi `default_server_config` ke `https://chat.mokibox.my.id`.

Di Swagger (`https://api.mokibox.my.id/api/docs/`):

1. Klik **Authorize**, login dengan user production yang disiapkan.
2. `GET /api/users/me` harus 200 dengan envelope `{"data": ...}`.
3. Marketplace: create listing → upload-intent → PUT foto → confirm → browse.
4. Contact seller harus 200 dengan `listing_id`, `seller_user_id`, `created`.
5. Live create harus 201 dengan `stream`, `rtmp_url`, `publish_token`.

## 6. Verifikasi Live dan Replay

1. Publish OBS ke `<rtmp_url>?token=<publish_token>`.
2. `GET /api/live/streams` harus menampilkan `is_live=true`.
3. `hls_url` harus menghasilkan playlist HLS.
4. Stop stream dua kali; keduanya harus 200/idempoten.
5. `GET /api/live/streams?include_ended=true` harus menampilkan status `ended`.
6. Ambil rekaman:
   `GET https://live.mokibox.my.id/playback/list?path=<path>`, lalu unduh URL
   `/playback/get?...&format=mp4`. File harus MP4 dan dapat diputar.

Perhatikan kapasitas volume `liverecordings`; retensi default 24 jam.

### 6a. Verifikasi Live Chat (Centrifugo)

1. Pastikan `migrations/023_live_chat.sql` sudah diterapkan dan container baru
   sehat: `docker compose ... ps redis-centrifugo centrifugo`.
2. Buat stream baru dari halaman demo atau Swagger. `GET
   /api/live/streams/<id>/chat/token` tanpa login harus 200 dengan
   `read_only=true`, `can_send=false`, dan `channel=live:<id>`.
3. Buka `https://api.mokibox.my.id/demo/live.html`, pilih stream, lalu login
   sebagai user kedua. Kirim pesan; host harus menerima pesan realtime tanpa
   refresh. Reload halaman harus memuat history dari PostgreSQL.
4. Login sebagai host, hapus pesan; penerima lain harus melihat tombstone.
   Pastikan tombol **ban** di tiap pesan berfungsi (memakai `author.id`), atau
   ban lewat `POST .../chat/bans`: semua pesan user kedua harus langsung
   menjadi tombstone (`deleted_message_ids` berisi id pesannya), kirim dari
   user kedua harus 403, dan user itu tetap bisa membaca. Unban harus 204.
5. Stop stream; UI harus langsung read-only (event `stream_ended`) dan kirim
   pesan harus 409 `LIVE_CHAT_STREAM_ENDED`. Stream yang diakhiri lewat
   hapus/nonaktif akun atau janitor abandoned juga mengirim `stream_ended`.
6. Jika ada masalah, cek `docker compose logs centrifugo api-gateway` dan
   pastikan origin halaman ada di `CENTRIFUGO_ALLOWED_ORIGINS` (403 pada
   handshake = origin ditolak, bukan masalah token).
7. Smoke tersedia di repo dan aman dijalankan terhadap staging/VPS dengan
   akun uji:
   `go run ./scripts/smoketest/phase15_live_chat` (HTTP) dan
   `python3 scripts/local/live_chat_ws_probe.py` (WebSocket). Jangan jalankan
   retensi (`SMOKE_CHAT_RETENTION=1`) pada database production.

## 7. Verifikasi Chat

- Element sudah di-host oleh compose di `https://chat.mokibox.my.id/` dan
  homeserver sudah dipatok di `deploy/element/config.json`.
- Setelah Zitadel + Tuwunel sehat, buat room demo sekali (jalankan di VPS):

  ```bash
  LOCAL=0 bash scripts/local/chat-room-provision.sh
  ```

  Script menulis `deploy/local/demo/matrix-room.json`; file ini dipakai tombol
  **Masuk & Buka Chat** di halaman demo.
- Buka `https://api.mokibox.my.id/demo/chat.html`, klik
  **🔐 Masuk & Buka Chat**, login `test1` / `MokiTest1-A`. Room terenkripsi
  harus langsung terbuka tanpa memilih homeserver.
- Buka halaman yang sama di Incognito, login `test2` / `MokiTest2-B`, lalu
  kirim pesan dua arah. Login kedua akun dulu sebelum mengirim pesan.
- Cek juga `https://chat.mokibox.my.id/config.json`; `default_server_config`
  harus menunjuk ke `https://chat.mokibox.my.id`.
- Untuk Shop → DM, lakukan Contact Seller lalu jalankan smoke DM pada
  environment yang memang ditujukan untuk VPS. Jangan memakai token demo lokal.

## 8. Go-live dan rollback

- Simpan log `docker compose logs api-gateway mediamtx tuwunel` jika ada error.
- Rollback aplikasi dengan menjalankan image versi sebelumnya; **jangan hapus
  volume** PostgreSQL/RustFS/liverecordings.
- Backup database dan volume sebelum upgrade berikutnya.

Tidak ada perubahan GitHub/VPS yang dilakukan dari sesi perbaikan lokal ini.
