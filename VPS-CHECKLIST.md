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
LIVE_CHAT_RETENTION=168h
```

`CENTRIFUGO_API_KEY` dan `CENTRIFUGO_TOKEN_SECRET` dipakai gateway dan
Centrifugo sekaligus, jadi jangan diubah hanya di satu tempat. Redis chat
(`redis-centrifugo`) terpisah dari Redis aplikasi/Asynq.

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
`022_live_chat.sql` wajib ada sebelum fitur diaktifkan. `022` membuat
`live_chat_messages`/`live_chat_bans`; terapkan **sebelum** recreate gateway
ber-`LIVE_CHAT_ENABLED=true`.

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
Untuk pemeriksaan konfigurasi tanpa menjalankan container:

```bash
docker compose -f docker-compose.yml -f docker-compose.ports.yml config -q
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

1. Pastikan `migrations/022_live_chat.sql` sudah diterapkan dan container baru
   sehat: `docker compose ... ps redis-centrifugo centrifugo`.
2. Buat stream baru dari halaman demo atau Swagger. `GET
   /api/live/streams/<id>/chat/token` tanpa login harus 200 dengan
   `read_only=true`, `can_send=false`, dan `channel=live:<id>`.
3. Buka `https://api.mokibox.my.id/demo/live.html`, pilih stream, lalu login
   sebagai user kedua. Kirim pesan; host harus menerima pesan realtime tanpa
   refresh. Reload halaman harus memuat history dari PostgreSQL.
4. Login sebagai host, hapus pesan; penerima lain harus melihat tombstone.
   Ban user kedua, lalu kirim dari user kedua harus 403; user itu tetap bisa
   membaca. Unban harus 204.
5. Stop stream; UI harus langsung read-only (event `stream_ended`) dan kirim
   pesan harus 409 `LIVE_CHAT_STREAM_ENDED`.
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

## 9. Verifikasi admin role (`feat/admin-role`)

1. Terapkan migrasi sebelum roll gateway:

   ```bash
   docker exec -i mokibox-postgres psql -U postgres -d mokibox \
     -v ON_ERROR_STOP=1 < migrations/023_admin_role.sql
   ```

2. Pastikan hanya satu admin dan seed sudah benar:

   ```bash
   docker exec -i mokibox-postgres psql -U postgres -d mokibox -c \
     "SELECT id, username, role FROM users WHERE role = 'admin';"
   ```

   User harus sudah login sekali sebelum `UPDATE ... SET role='admin'`.
   Jika unique index menolak, berarti sudah ada admin lain; turunkan role
   admin lama dulu, jangan hapus barisnya.

3. Login sebagai admin di Swagger (`/api/docs/`) lalu cek:

   - `GET /api/users/me` → `"is_admin": true`.
   - `GET /api/admin/users/<user_id>` → profil unfiltered.
   - `GET /api/admin/users/<user_id>/videos` → termasuk video non-READY.
   - `GET /api/admin/videos/<video_id>` dan
     `GET /api/admin/comments/<comment_id>` → detail unfiltered.
   - `DELETE /api/admin/videos/<video_id>` dan
     `DELETE /api/admin/comments/<comment_id>` → 204.
   - `DELETE /api/users/me` sebagai admin → 403 (guard anti-lockout).

4. Login sebagai user biasa: semua `/api/admin/*` harus 403 `FORBIDDEN`.

5. Cek audit:

   ```bash
   docker exec -i mokibox-postgres psql -U postgres -d mokibox -c \
     "SELECT action, target_type, target_id, actor_type, created_at
        FROM admin_audit_log ORDER BY created_at DESC LIMIT 10;"
   ```

6. Moderasi chat: sebagai admin, hapus pesan di stream mana pun
   (`DELETE /api/live/streams/<id>/chat/messages/<msg_id>`) tanpa menjadi
   host/moderator. Role pesan admin harus `moderator`, bukan `host`.

## 10. Verifikasi account ban (`feat/account-bans`)

1. Terapkan migrasi sebelum roll gateway:

   ```bash
   docker exec -i mokibox-postgres psql -U postgres -d mokibox \
     -v ON_ERROR_STOP=1 < migrations/024_account_bans.sql
   ```

2. Pastikan kolom dan constraint ada:

   ```bash
   docker exec -i mokibox-postgres psql -U postgres -d mokibox -c \
     "SELECT id, username, banned_at, banned_until, ban_reason, ban_id
        FROM users WHERE banned_at IS NOT NULL;"
   ```

3. Login sebagai admin, lalu ban user percobaan dengan durasi:

   ```bash
   curl -sS -X POST "$API/api/admin/users/<user_id>/ban" \
     -H "Authorization: Bearer <admin_token>" \
     -H "Content-Type: application/json" \
     -d '{"reason":"uji ban sementara","duration_hours":24}'
   ```

   Respons harus `200`, berisi `ban_id` dan `warnings` (kosong jika
   MediaMTX/Centrifugo sehat). Ulangi dengan body
   `{"reason":"uji ban permanen"}`; `banned_until` harus `null`.

4. Sebagai user yang dibanned:

   - `GET /api/users/me` → `200` dan `is_admin:false`.
   - `GET /api/users/me/ban` → `200` dengan `is_banned:true`, reason, dan
     `ban_id` yang sama seperti respons admin.
   - `DELETE /api/users/me` → tetap boleh (hapus akun permanen).
   - `GET /api/videos`, `GET /api/users/<id>`, komentar, live chat, dan
     marketplace → `403 ACCOUNT_BANNED`.

5. Dari akun lain, verifikasi konten hilang:

   - Profil dan `GET /api/users/<banned_id>/videos` → `404`.
   - Video banned tidak muncul di feed/search/hashtag/share page.
   - Komentar banned menjadi tombstone `deleted:true` tanpa konten/author;
     reply di bawahnya tetap terlihat dan `comments_count` tidak berubah.
   - Jika host sedang live: stream berhenti dan koneksi chat terputus.
   - Listing marketplace dan DM ke akun banned tidak bisa diakses/dikirim.

6. Unban dan verifikasi pemulihan:

   ```bash
   curl -sS -X DELETE "$API/api/admin/users/<user_id>/ban" \
     -H "Authorization: Bearer <admin_token>" -i
   ```

   Harus `204`; profil/konten kembali terlihat dan user bisa memanggil API
   terautentikasi lagi. Unban akun yang sudah bersih juga `204` tanpa audit
   baru.

7. Uji ban sementara kedaluwarsa tanpa menunggu: set `banned_until` ke masa
   lalu lewat SQL, lalu panggil API sebagai user. Middleware harus
   mengizinkan lagi walau kolom belum dibersihkan:

   ```bash
   docker exec -i mokibox-postgres psql -U postgres -d mokibox -c \
     "UPDATE users SET banned_until = NOW() - INTERVAL '1 minute'
        WHERE id = '<user_id>';"
   ```

8. Cek audit:

   ```bash
   docker exec -i mokibox-postgres psql -U postgres -d mokibox -c \
     "SELECT action, target_type, target_id, metadata, created_at
        FROM admin_audit_log
       WHERE action IN ('user.ban','user.unban')
       ORDER BY created_at DESC LIMIT 10;"
   ```

9. Cek cache header anonim:

   ```bash
   curl -sSI "$API/api/videos/<video_id>" | grep -i cache-control
   curl -sSI "$API/v/<video_id>" | grep -i cache-control
   ```

   Keduanya harus `public, max-age=0, must-revalidate` (bukan
   `max-age=60`/`max-age=3600`). Presence `Vary: Authorization` pada detail.
   URL presigned R2/HLS yang sudah diberikan tetap valid sampai expiry.

## 11. Verifikasi ban appeals (`feat/ban-appeals`)

1. Terapkan migrasi sebelum roll gateway:

   ```bash
   docker exec -i mokibox-postgres psql -U postgres -d mokibox \
     -v ON_ERROR_STOP=1 < migrations/025_ban_appeals.sql
   ```

2. Sebagai user yang sedang dibanned (punya `ban_id` aktif):

   ```bash
   curl -sS -X POST "$API/api/users/me/ban-appeal" \
     -H "Authorization: Bearer <banned_token>" \
     -H "Content-Type: application/json" \
     -d '{"message":"Mohon tinjau ulang, konten saya tidak melanggar."}'
   ```

   Respons harus `201` dengan `status:"open"` dan `ban_id` yang sama
   dengan ban aktif. Kirim lagi dengan body sama harus `409`
   `APPEAL_CONFLICT` (satu appeal per periode ban). `GET
   /api/users/me/ban` harus menyertakan objek `appeal`.

3. Sebagai user yang tidak dibanned, `POST /api/users/me/ban-appeal`
   harus `400 VALIDATION_ERROR`.

4. Login sebagai admin, lalu list dan detail appeal:

   ```bash
   curl -sS "$API/api/admin/ban-appeals?status=open" \
     -H "Authorization: Bearer <admin_token>"
   curl -sS "$API/api/admin/ban-appeals/<appeal_id>" \
     -H "Authorization: Bearer <admin_token>"
   ```

   Non-admin harus `403 FORBIDDEN`. Appeal yang sudah direview tidak boleh
   direview lagi (`409 APPEAL_CONFLICT`).

5. Review reject (ban tetap aktif):

   ```bash
   curl -sS -X POST "$API/api/admin/ban-appeals/<appeal_id>/review" \
     -H "Authorization: Bearer <admin_token>" \
     -H "Content-Type: application/json" \
     -d '{"action":"reject","reason":"pelanggaran terbukti"}'
   ```

   Status menjadi `rejected`; user masih dibanned (API terautentikasi
   selain exempt tetap `403 ACCOUNT_BANNED`).

6. Review accept pada appeal baru (ban dicabut):

   ```bash
   curl -sS -X POST "$API/api/admin/ban-appeals/<appeal_id>/review" \
     -H "Authorization: Bearer <admin_token>" \
     -H "Content-Type: application/json" \
     -d '{"action":"accept","reason":"banding diterima"}'
   ```

   Status menjadi `accepted`; `users.banned_at`/`banned_until`/`ban_id`
   kosong dan user bisa memanggil API lagi.

7. Verifikasi supersede: saat appeal masih `open`, admin ban ulang user
   (`POST /api/admin/users/<id>/ban` dengan `ban_id` baru). Appeal lama
   harus berstatus `superseded`, dan user bisa mengirim satu appeal baru
   untuk `ban_id` baru.

8. Verifikasi janitor: buat ban sementara, ajukan appeal, lalu set
   `banned_until` ke masa lalu lewat SQL dan tunggu ±1 menit. Appeal
   `open` harus berubah menjadi `closed`.

9. Cek audit:

   ```bash
   docker exec -i mokibox-postgres psql -U postgres -d mokibox -c \
     "SELECT action, target_type, target_id, metadata, created_at
        FROM admin_audit_log
       WHERE action IN ('appeal.accept','appeal.reject')
       ORDER BY created_at DESC LIMIT 10;"
   ```

10. Hapus akun yang punya appeal (sebagai pemilik atau via webhook) lalu
    pastikan baris `ban_appeals` user itu ikut terhapus dalam transaksi
    yang sama:

    ```bash
    docker exec -i mokibox-postgres psql -U postgres -d mokibox -c \
      "SELECT COUNT(*) FROM ban_appeals WHERE user_id = '<user_id>';"
    ```
