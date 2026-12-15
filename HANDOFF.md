# Handoff — Domain-Asli Lokal (fase migrasi) → Prod-VPS next

## Update 2026-12-12 — Live chat Centrifugo v6 (branch `feat/live-chat`)

Status: **implemented + local E2E verified; belum di-deploy ke VPS**. Branch
dibuat dari `origin/main` `2c1e4e4`; semua perubahan belum di-commit/di-push.
Jangan merge/approve PR siapa pun dari sesi ini.

**Arsitektur**

- PostgreSQL tetap source of truth. `live_chat_messages` menyimpan snapshot
  nama/username/role; pesan dihapus soft-delete dan history mengembalikan
  tombstone `{id,deleted:true}`. `live_chat_bans` menyimpan ban per stream.
- Centrifugo v6.10.5 OSS, channel `live:<stream_id>`. Browser tidak pernah
  subscribe/publish sendiri: connection JWT membawa klaim server-side
  `channels` (satu channel), `allow_subscribe_for_client=false`,
  `allow_publish_for_client=false`, history 100 pesan / 1 jam,
  `force_recovery=true`. Publish hanya dari gateway ke HTTP API internal
  `centrifugo:8001`.
- Guest boleh membaca (`sub=guest:<uuid>` dari query `guest_id`). Klien wajib
  mengirim **`guest_id` yang sama** di setiap request token (termasuk saat
  refresh); kalau `sub` berubah, Centrifugo menutup socket dengan 3500 dan
  klien berhenti reconnect. Kirim, hapus, ban/unban, dan list-ban butuh
  Zitadel JWT. Host stream + user di `LIVE_CHAT_MODERATOR_USER_IDS` boleh
  moderasi; host/moderator tidak bisa dibanned.
- Ban hanya memblokir kirim; target tetap bisa membaca. Stream `ended`
  read-only; stop stream mem-publish `stream_ended` agar UI langsung berubah.
- Redis khusus `redis-centrifugo` (tanpa AOF, `maxmemory 64mb`,
  `allkeys-lru`) supaya cache chat tidak menyentuh Redis Asynq.
- Retensi: janitor live (interval 1 menit) menghapus chat/ban untuk stream
  `ended` lebih lama dari `LIVE_CHAT_RETENTION` (default `168h`) dalam batch
  1000. Account deletion menghapus pesan/ban user, chat di stream yang ia
  host, dan men-null-kan `deleted_by`/`created_by` sebelum `TombstoneUser`.
- Endpoint: `GET .../chat/token`, `GET .../chat/messages`,
  `GET .../chat/presence`, `POST .../chat/messages`,
  `DELETE .../chat/messages/{id}`, `GET/POST .../chat/bans`,
  `DELETE .../chat/bans/{user_id}`. Swagger punya tag **Live Chat**, skema,
  dan response 403/409/422/503.

**Env produksi (isi di `.env` VPS SEBELUM `git pull`/compose)**

```dotenv
LIVE_CHAT_ENABLED=true
CENTRIFUGO_API_URL=http://centrifugo:8001
CENTRIFUGO_WS_URL=wss://api.mokibox.my.id/centrifugo/connection/websocket
CENTRIFUGO_API_KEY=<openssl rand -hex 32>
CENTRIFUGO_TOKEN_SECRET=<openssl rand -hex 32, min 32 char>
CENTRIFUGO_REDIS_PASSWORD=<openssl rand -hex 24>
CENTRIFUGO_ALLOWED_ORIGINS="https://mokibox.my.id https://www.mokibox.my.id https://api.mokibox.my.id"
CENTRIFUGO_CONNECTION_LIMIT=10
LIVE_CHAT_TOKEN_TTL=2h
LIVE_CHAT_RETENTION=168h
LIVE_CHAT_PRESENCE_CACHE_TTL=5s
LIVE_CHAT_MODERATOR_USER_IDS=
```

`CENTRIFUGO_API_KEY`/`CENTRIFUGO_TOKEN_SECRET` dipakai oleh gateway **dan**
Centrifugo, jadi nilainya harus sama (compose meneruskan variabel `.env` yang
sama ke kedua service). Jangan pernah menaruh API key di browser.
`CENTRIFUGO_ALLOWED_ORIGINS` berisi spasi, jadi **kutip nilainya** di `.env`;
`scripts/local/*.sh` meng-`source` file itu dan nilai tanpa kutip akan
dieksekusi sebagai perintah shell.

**Deploy VPS (aaPanel)**

1. Backup DB; tambahkan env di atas ke `.env` (600) sebelum pull.
2. Terapkan `migrations/022_live_chat.sql` **sebelum** recreate gateway.
   Forward-only; cek `to_regclass` sesudahnya.
3. Naikkan service baru + gateway memakai tiga file eksplisit:
   `docker compose -f docker-compose.yml -f docker-compose.override.yml -f docker-compose.ports.yml up -d redis-centrifugo centrifugo`
   lalu `build api-gateway` + `up -d --no-deps api-gateway`.
   Port publik hanya `127.0.0.1:8187:8000`; API/health Centrifugo ada di
   `:8001` internal dan tidak boleh dipublikasikan ke host.
4. Tambahkan location ini ke vhost aaPanel `api.mokibox.my.id` (di atas
   `location /`):

```nginx
location /centrifugo/ {
    proxy_pass http://127.0.0.1:8187/;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto https;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;
    proxy_buffering off;
}
```

`proxy_pass` memakai trailing slash agar `/centrifugo/connection/websocket`
diteruskan sebagai `/connection/websocket`. `CENTRIFUGO_ALLOWED_ORIGINS`
harus memuat origin halaman SPA (bukan origin WebSocket), karena browser
mengirim `Origin` halaman. Origin yang tidak terdaftar ditolak saat handshake
(403).

**Verifikasi (nyata, sudah dijalankan di lokal)**

- `gofmt`, `go build ./...`, `go vet ./...`, `staticcheck ./...`, `go test
  ./...`, `go test -race ./...`, `sqlc generate` (tanpa drift), `docker
  compose config -q`, `nginx -t`.
- `bash scripts/local/qc.sh` → **14 PASS / 0 FAIL** (termasuk live chat HTTP
  dan WebSocket; skripnya memakai `test1`/`test2` lokal).
- `go run ./scripts/smoketest/phase15_live_chat` → **39 PASS / 0 FAIL**
  (guest token, idempotensi, ban/unban, delete/tombstone, ended 409, retensi
  SQL 168 jam).
- `python3 scripts/local/live_chat_ws_probe.py` → **12 PASS / 0 FAIL**
  (WebSocket lewat nginx lokal, `connect.subs`, publication `message`,
  `message_deleted`, `stream_ended`).
- Redocly lint Swagger: lolos (2 warning lama: `info.license`, scope Zitadel).
- Container Centrifugo v6.10.5 dengan env persis compose: publish API,
  presence_stats, health `:8001` 200, `/api` publik 404, origin salah 403,
  origin benar 101, JWT `channels` diterima dan push publication diterima.
- Belum bisa dijalankan lokal: handshake/CORS lewat aaPanel produksi dan
  smoke dengan user production. Itu tetap tugas deploy.

**Catatan/keputusan yang perlu dikonfirmasi pemilik**

- Chat aktif untuk stream `created` (belum `ended`); liveness nyata tetap
  dari MediaMTX.
- Retensi default 168 jam; bisa diubah lewat env tanpa deploy kode.
- Ban memblokir kirim saja, bukan membaca.
- Account deletion menghapus seluruh chat di stream yang di-host user itu.
- Redis chat terpisah dari Redis aplikasi/Asynq.

## Update 2026-12-09 — Issue #131: chat Matrix tanpa login ulang

- Keputusan `sub` ↔ localpart: JWT `sub` = Zitadel `sub` (`users.zitadel_id`), jadi
  Matrix ID = `@<zitadel_id huruf kecil>:chat.mokibox.my.id`. Provider SSO Tuwunel
  juga diset `userid_claims = ["sub"]` + `trusted = true` (compose), jadi Element SSO
  dan jalur JWT memakai localpart yang sama (satu orang = satu akun). Akun SSO lama
  berlocalpart username Zitadel (mis. `@pratama20747`) TIDAK terhubung; login berikutnya
  membuat akun `@<sub>` baru (staging, dampak kecil).
- `POST /api/chat/token` (auth, 10/menit/user) menerbitkan JWT HS256 60 dtk
  (`iss=mokibox-api`, `aud=mokibox-chat`). Aktif hanya bila `CHAT_JWT_SECRET` terisi.
- `[global.jwt]` di `deploy/tuwunel/tuwunel.toml`; kunci via `TUWUNEL_JWT__KEY`
  (nama env bersarang BELUM diuji di v1.8.1; cek `GET /_matrix/client/v3/login`
  memuat `org.matrix.login.jwt` setelah deploy).
- `prompt=login` dihapus dari kedua compose; `sso-boot.html` tidak lagi menghapus
  storage (kecuali `?switch=1`); `force_verification` -> false.
- Deploy wajib menambah `CHAT_JWT_SECRET` ke `.env` (compose gagal start tanpanya).

## Update 2026-12-04 — Public video share / Open Graph (issue #120)

Backend-only; tidak ada migrasi DB, tidak ada dependensi baru.

- `GET /api/videos/:id` kini **auth opsional**. Anonymous hanya melihat video
  `READY` milik akun aktif non-privat; `liked_by_me`/`is_owner` selalu `false`,
  `retry_count` dihilangkan. Semua kegagalan tetap `404` identik.
- `VideoObject.share_url` = `<PUBLIC_WEB_URL>/v/<id>` (default `API_BASE_URL`),
  hanya terisi untuk `READY` + owner non-privat. Tidak pernah memakai header
  `Host`, jadi host spoofing tidak bisa mencemari tautan.
- `GET /v/<id>` menyajikan HTML Open Graph/Twitter + canonical yang di-escape
  (anti-XSS), `GET /v/<id>/thumbnail` menyajikan JPEG stabil (bukan presigned
  R2 yang kedaluwarsa). `404` tanpa metadata untuk video yang tidak boleh
  dibagikan. Jika `PUBLIC_APP_URL` diisi, manusia diarahkan ke
  `<PUBLIC_APP_URL>/v/<id>`; crawler tetap mendapat metadata.
- Cache: anonymous detail `public, max-age=0, must-revalidate` + `Vary: Authorization`
  (revalidasi wajib supaya ban/hapus langsung berlaku; URL presigned tetap
  valid sampai expiry); login `private, no-store`; error & 404 `no-store`;
  thumbnail `max-age=0, must-revalidate` (tanpa `immutable`, #144/#149; edge
  aaPanel punya proxy cache) + ETag; HEAD didukung (#145).
- **Env baru (opsional di `.env`):** `PUBLIC_WEB_URL`, `PUBLIC_APP_URL`
  (keduanya sudah diteruskan `docker-compose.yml`; kosong = fallback aman).
- **Wajib di edge prod:** selain `/api/`, vhost `api.mokibox.my.id` harus
  mem-proxy `/v/` ke `api-gateway:8080`. Tanpa itu share link 404 di nginx.
  Salinan compose ada di `deploy/nginx/default.conf`; aaPanel diedit manual.
- Rate limit anonymous detail/share memakai konfigurasi feed
  (`FEED_RATE_LIMIT_PER_MIN`) dengan bucket terpisah, sehingga membuka share
  link tidak menghabiskan kuota home feed.

## Update 2026-12-03 — Status deploy aktual Chat/Live/Marketplace (diverifikasi read-only)

zyone men-deploy tumpukan #97–#104 ke VPS pada 2026-12-02 (HEAD VPS `5c602fa` = `main`).

**Jalan:** `mokibox-api-gateway`, `transcoder-worker` (image di-rebuild 2026-12-02),
`mediamtx`, `element`, `tuwunel`; migrasi 009–018 + 016 terpasang (6/6 tabel,
2/2 kolom diverifikasi). `healthz` 200, `/api/live/streams` 200,
`/api/live/mediamtx/auth` dari luar 403, tanpa 5xx, tenant lain tidak terganggu.
RTMP `11935/tcp` terjangkau dari luar. `tuwunel` di-recreate dengan tiga file
compose sehingga `127.0.0.1:8183` listen (2026-12-03).

**Edge selesai (2026-12-03):** DNS A `chat.`/`live.mokibox.my.id` ada; HTTPS
Let's Encrypt terpasang (berlaku s/d 2027-03-03). Diverifikasi dari luar dengan
verifikasi TLS: `chat.` `/config.json`, `/_matrix/client/versions`,
`/_matrix/client/v3/login` (SSO Zitadel terdaftar) = 200; `live.` HTTP→301 HTTPS;
`api.` `healthz` 200, `/api/live/streams` 200, `/api/live/mediamtx/auth` 403.
- Vhost `live.mokibox.my.id` di aaPanel **ditulis/dikelola tangan** (aaPanel gagal
  "SSL deployment failed" karena vhost proxy-only tanpa template standar). Blok
  `/.well-known/` dilayani dari webroot (bukan MediaMTX) supaya ACME HTTP-01 jalan;
  cert diterbitkan lewat aaPanel lalu `ssl_certificate` ditulis manual ke
  `/www/server/panel/vhost/cert/live.mokibox.my.id/`. Backup konfigurasi:
  `live.mokibox.my.id.conf.bak-before-wellknown-20261203` dan
  `...bak-before-ssl-20261203`. **Perpanjangan cert (~Feb 2027)**: pantau; bila
  aaPanel gagal men-deploy ulang, perbarui via UI lalu `nginx -s reload`.
- Belum terbukti: UDP `8189`/`8890` (firewall cloud) dan publish/tonton stream nyata
  lewat `https://live.mokibox.my.id` (tes alur penuh butuh login Zitadel).

**Drift & kebersihan:**
- `docker-compose.yml` di VPS dimodifikasi tangan (client ID/secret Zitadel chat
  hardcode) + `.env.bak` tak terlacak. Perbaikan resmi: PR #114 (kutipan nilai
  OIDC Tuwunel). Setelah merge: `git checkout docker-compose.yml` di VPS.
- Secret client `mokibox_chat` sempat tampil di transkrip review → **rotasi**
  di Zitadel, simpan di `.env` (600), recreate tuwunel (tiga file compose).
- VPS ini **staging** (keputusan pemilik 2026-12-03): rotasi secret/password
  Zitadel dan callback `mokibox_web` tidak dikejar. SSH root password masih
  aktif (`PasswordAuthentication yes`) — tidak diubah (bisa mengunci akun lain).
- Gotcha: container yang dibuat tanpa `docker-compose.ports.yml` tidak punya port
  loopback; selalu pakai tiga file (`-f docker-compose.yml -f docker-compose.override.yml -f docker-compose.ports.yml`).

PR #114, #115, #116 sudah di-merge ke `main` (2026-12-03). PR terbuka: #112 (hashtag
backend; direview 2026-12-03: lulus build/vet/test/integrasi/-race + smoke HTTP 2x,
migrasi 019 idempoten; konflik HANDOFF diselesaikan dengan merge `main`). Issue deploy: #105.

## Update 2026-12-03 — Hashtag (issue #110) SUDAH DEPLOY ke VPS staging

HEAD VPS = `main` (`2457107`, repo bersih). Urutan yang dijalankan: backup
`pg_dump` (`/root/mokibox-backups/20261203-hashtag/tiktok.dump`, mode 600) →
migrasi `019_hashtags.sql` → build + recreate **hanya** `mokibox-api-gateway`
(`up -d --no-deps` dengan tiga file compose; daftar container tenant sebelum dan
sesudah sama) → backfill → `HASHTAGS_ENABLED=true` → recreate gateway.

- **Perbaikan setelah review (PR #117):** race `UpsertHashtag` (0 baris saat
  tag baru yang sama di-insert bersamaan → confirm 500), deadlock urutan tag
  berlawanan (tag kini di-upsert terurut), parser menerima combining mark
  (Thai/Devanagari/Arab), backfill hanya menulis selisih link. Tes integrasi
  DB nyata (`-tags=integration`) untuk ketiganya.
- **PR #118:** `HASHTAGS_ENABLED` tidak diteruskan ke container karena service
  `api-gateway` tidak punya `env_file`; kini ada di `docker-compose.yml`
  (default `false`). Mengisi `.env` saja tidak cukup tanpa baris compose ini.
- **PR #119:** Swagger hashtag (4 path, tag `Hashtags`, `VideoObject.hashtags`)
  lewat `scripts/local/add_hashtags_swagger.py` (spec dikelola skrip, bukan swag).
- **Backfill di VPS:** 9 video dipindai, 1 tag (`fyp`), 1 link; dry-run
  dahulu, run kedua 0 perubahan. VPS tidak punya Go: binary dikompilasi di
  laptop (`CGO_ENABLED=0 GOOS=linux`) lalu dijalankan di container `alpine` pada
  jaringan `mokibox_backend` dengan `DATABASE_URL` dari `.env` (role `tiktok_api`).
- **Diverifikasi dari luar** (`--resolve api.mokibox.my.id:443:43.157.227.130`):
  `/api/hashtags/fyp` 200 `{name, videos_count:1}` (huruf besar dinormalisasi),
  `/trending` dan `/search?q=fy` 200, `bad%23name` 400 `VALIDATION_ERROR`,
  `swagger.json` memuat 4 path hashtag. `trending` kosong karena baru 1 video
  bertag dan cache 60 dtk.
- **Keputusan owner:** autocomplete dengan prefix sangat lebar (Seq Scan, ~44–122
  ms pada 50 ribu video) dinilai tidak bermasalah; tidak ada counter/prefix
  minimum. Tinjau ulang bila p95 > 50 ms pada data produksi.

**Jebakan operasional (jangan diulang):**
- `/etc/hosts` di laptop pengembang memetakan `api.mokibox.my.id` ke demo lokal;
  tes ke VPS **wajib** pakai `--resolve ...:43.157.227.130`, kalau tidak yang
  kena stack lokal (flag mati, Swagger lama) dan terlihat seperti 404.
- `.env` VPS tidak berakhir dengan newline; `echo X >> .env` menempel di akhir
  baris terakhir (`ZITADEL_CHAT_CLIENT_SECRET`). Sudah diperbaiki (backup
  `env.before-fix` di folder backup di atas). Selalu pastikan newline sebelum
  menambah baris, mis. `sed -i -e '$a\' .env` dulu.
- Container gateway tidak punya `sh`/`env`; cek env lewat `docker compose ... config`.

**Backlog baru:** #120 (tautan share publik + pratinjau Open Graph) dan #121
(unduh video: presigned, izin pemilik, artefak MP4) untuk zyone; #121 punya tiga
keputusan produk yang menunggu jawaban owner.

## Update 2026-12-02 — Hashtag backend (issue #110), implementasi awal (deploy: lihat update 2026-12-03 di atas)

**State:** branch `feat/hashtag` (PR terpisah, tidak di-merge). Base `main`
`5c602fa`. Tidak ada deploy, tidak ada perubahan infra.

- **Migrasi baru:** `019_hashtags.sql` (`hashtags`, `video_hashtags`,
  index prefix + index halaman, grant `tiktok_api` saja). Forward-only dan
  `IF NOT EXISTS`. Tambahkan ke `sqlc/sqlc.yaml`; sudah di-generate ke
  `shared/db`. Jangan dicampur dengan migrasi 009–018 yang belum terpasang.
- **Parser:** `shared/hashtag` (lowercase + NFC, maks 100 rune, 30 tag unik
  per video, `abc#def`/URL fragment bukan tag). Dipakai juga oleh backfill.
- **Write path:** `POST /api/videos/confirm` mem-parse `description` dan
  meng-upsert/link tag di transaksi yang sama dengan flip
  `PENDING_UPLOAD → PROCESSING`; gagal link = rollback, video tetap
  `PENDING_UPLOAD`.
- **Read path:** `GET /api/hashtags/{search,trending,:name,:name/videos}`,
  auth opsional, filter visibilitas sama dengan feed. `VideoObject.hashtags`
  kini terisi di feed, detail, search, `/users/:id/videos`, dan halaman
  hashtag. Tidak ada counter denormalisasi.
- **Flag:** `HASHTAGS_ENABLED` (default `false`) hanya menyembunyikan
  endpoint baca (`404`); write path tetap jalan sehingga enabling tidak
  butuh downtime.
- **Backfill:** `make backfill-hashtags` (atau `-dry-run=true`). Idempoten
  (diff per video dalam satu transaksi: hanya menulis link yang berbeda;
  run kedua = 0 perubahan).
- **Smoke:** `make smoke-hashtags-local` (butuh `DATABASE_URL` + migrasi
  019) menjalankan HTTP nyata 2x berturut-turut: flag off = 404, 400/404/401,
  visibilitas anon vs viewer, pagination 55 video limit 20 (20/20/15),
  autocomplete, trending 24 jam + cache 60 detik, dan `VideoObject.hashtags`
  selalu array. Redis tidak dipakai jalur baca.
- **EXPLAIN (50k video / 1000 tag / ~100k link):** list dan count memakai
  `idx_video_hashtags_hashtag` → `videos_pkey` tanpa Seq Scan di `videos`;
  autocomplete memakai `idx_hashtags_name_prefix`; trending memakai
  `idx_videos_feed`. Search prefix lebar masih hash-join `video_hashtags`
  (11k kandidat) — masih di bawah target 50 ms; pindah ke counter kalau
  p95 > 50 ms.
- **Sengaja belum:** sinkronisasi caption edit — belum ada endpoint edit
  caption; jika nanti ditambah, panggil parser + relink di transaksi yang
  sama.
- **Gate:** `go build ./...`, `go vet ./...`, `go test ./... -race`,
  `sqlc generate` diff nol, migrasi 019 dua kali di DB kosong, smoke HTTP 2x
  PASS. Belum diuji terhadap R2 asli atau di deploy.

## Update 2026-12-02 — Review & merge tumpukan zyone (#97–#102), (deploy: lihat update 2026-12-03)

**State:** semua kode Chat E2EE + Marketplace + Live sudah di `main`
(`109eb84`). **Belum ada yang di-deploy ke VPS.** Deploy dikerjakan zyone
mengikuti issue **#105** (langkah + rollback + verifikasi).

- **Review:** build/vet/test, `-race`, tes integrasi PG (DB sementara), dan
  migrasi 001–018 di DB kosong lulus pada tumpukan penuh. Tidak dijalankan
  oleh reviewer: tes browser, SSO Zitadel, RTMP→HLS→replay (butuh stack
  penuh) — klaim zyone soal itu belum terverifikasi independen.
- **Temuan & fix (di `main`):**
  - `8e52cca` — host port RTMP prod **1935 → 11935**. 1935 dan
    `127.0.0.1:8888` sudah dipakai tenant lain (`hl-backend-mediamtx-1`);
    `LIVE_RTMP_PORT=11935` wajib di `.env` VPS.
  - `8d94626` (#104) — port loopback `127.0.0.1:8182–8186` di
    `docker-compose.ports.yml` (element 8182, tuwunel 8183, mediamtx
    HLS 8184 / WHEP 8185 / playback 8186). Edge prod = aaPanel, hanya bisa
    proxy ke loopback; 8888 tidak dipakai.
- **Gotcha deploy:**
  - Jangan `docker compose up -d` tanpa nama service: container `nginx`
    (publish 80/443) ikut naik dan bentrok dengan aaPanel. Naikkan per
    service: `tuwunel element mediamtx api-gateway transcoder-worker`.
  - Perubahan `deploy/nginx/default.conf` tidak berlaku di prod; vhost
    `chat.`/`live.` dibuat manual di aaPanel, dan vhost `api.` harus
    menolak `/api/live/mediamtx/auth` (403).
  - Migrasi 009–015, 017, 018 forward-only dan **tidak idempoten**: jalankan
    tepat sekali, sebelum recreate gateway (016 sudah terpasang).
  - Memori host ±2,4 GB tersedia; stack baru ±1,6 GB (batas). Pantau
    `docker stats`.
  - `scripts/zitadel-provision-prod.sh`: `ADMIN_PASS` kini WAJIB di-set
    (default `Password1!` dihapus). Rotasi password admin first-instance
    bila masih bawaan.
  - Firewall cloud: buka `11935/tcp`, `8189/udp`, `8890/udp`.
- **Insiden proses:** `gh pr merge --delete-branch` pada PR bertumpuk menutup
  otomatis #99/#101/#102 (base-nya terhapus). Isinya masuk lewat **#103**
  (tumpukan penuh → `main`). Lain kali: merge tanpa `--delete-branch`, atau
  retarget PR anak ke `main` dulu.
- **Terbuka:** D4 (RTMP plaintext, token TTL 12h) ditunda; callback
  `mokibox_web` Zitadel masih domain lama (smoke butuh `SMOKE_REDIRECT_URI`);
  Go 1.26 ditunda ke PR maintenance.

## Update 2026-11-30 — Element self-hosted + Replay/VOD

- **Chat UI:** Element Web `v1.12.36` berjalan sebagai service compose
  `element` di `https://chat.mokibox.my.id/`. Homeserver dipatok di
  `deploy/element/config.json`; nginx mengarahkan `/_matrix/` dan
  `/.well-known/matrix/` ke Tuwunel, `/` ke Element. Pengguna tidak pernah
  memilih atau mengetik homeserver.
- **Login satu klik:** tombol **Masuk & Buka Chat** membuka SSO Zitadel, lalu
  `deploy/element/sso-boot.html` menukar token Matrix, mengisi sesi Element,
  dan langsung membuka room terenkripsi. Diuji Playwright: `test1` + `test2`
  kirim/terima dua arah (`CHAT_SEND_E2E_OK`), tanpa prompt homeserver.
- **Room demo bersih:** `scripts/local/chat-room-provision.sh` membuat room
  terenkripsi baru tanpa histori pesan lama. Room lama sudah di-leave kedua
  akun; room admin Tuwunel disembunyikan oleh `deploy/element/moki-demo.js`.
  Room final: `!xIkfS5zQJ7inlB9TVH:chat.mokibox.my.id`.
- **Login anti auto-login:** provider Tuwunel mengirim
  `extra_authorization_parameters = { prompt = "login" }`, jadi Zitadel selalu
  menampilkan form login (tidak memakai sesi browser lama). `sso-boot.html`
  membersihkan localStorage/sessionStorage/IndexedDB Element sebelum membuat
  sesi baru, sehingga ganti akun tidak lagi memunculkan “Tidak dapat memulihkan
  sesi”. Login demo SPA juga memakai `prompt=login`.
- **Replay/VOD:** MediaMTX native recording + playback, retensi 24 jam,
  dilayani nginx di `/playback/`; sudah terbukti publish → HLS → stop →
  `/playback/list` → MP4 (H264+AAC).
- **Demo lokal:** satu listing marketplace aktif; halaman demo `/demo/`
  tersedia juga di config produksi (`deploy/nginx/default.conf`).
- **Catatan:** Element tetap menampilkan toast opsional “Verifikasi sesi ini”
  atau “Aktifkan notifikasi” pada perangkat baru; helper demo menutupnya
  otomatis. Jika muncul, klik **Nanti** / **Abaikan**.

## Chat + Marketplace + Live — local demo siap (2026-11-28, branch `feat/chat-live-marketplace`)

Status: ketiga fitur **jalan dan terverifikasi lokal**, belum di-push dan belum
dideploy ke VPS. Panduan non-teknis untuk supervisor: `DEMO-LOKAL.md`.

- **Chat:** Tuwunel `v1.8.1` sebagai Matrix homeserver di
  `chat.mokibox.my.id`, OIDC ke Zitadel, federation dan public registration
  mati. Redirect URI Zitadel **harus** persis
  `https://chat.mokibox.my.id/_matrix/client/unstable/login/sso/callback/<ZITADEL_CHAT_CLIENT_ID>`
  (bug C2: path lama `/_tuwunel/sso/callback/...` membuat endpoint SSO 500).
  Login SSO headless test1/test2, pembuatan room `m.megolm.v1.aes-sha2`,
  invite/join, dan pesan sudah diverifikasi. Relay Go DM tetap ada dan dipakai
  untuk chat dari Shop; local demo menyalakan `DM_E2EE_ENABLED=true`.
- **Marketplace:** implementasi `feat/marketplace-v1-c2c` dipulihkan ke branch
  ini. Query `IsDMRecipientAllowed` berada di
  `sqlc/queries/marketplace_dm.sql`; query DM main tidak ditimpa. Migrasi:
  012–014 + 016. **Bug C1 diperbaiki:** key-bundle dan send DM sekarang memakai
  `IsDMRecipientAllowed`, sehingga contact grant Marketplace mengizinkan DM dua
  arah tanpa mutual follow. Integration test real-PostgreSQL menutup kasus ini.
  Flag default produksi tetap `MARKETPLACE_ENABLED=false`; local demo menyalakan.
- **Live:** MediaMTX `1.15.5` + migration `017_live_streams.sql`. RTMP/SRT
  ingest, HLS/WebRTC playback, publish token HMAC terikat path, public
  list/detail, owner-only stop. `deploy/mediamtx/mediamtx.yml` sudah divalidasi;
  `authHTTPExclude` wajib berupa daftar objek `action` pada versi ini.
  Demo browser mem-publish lewat WHIP; offer dimodifikasi agar hanya H264 supaya
  HLS MediaMTX jalan (VP8 tidak didukung HLS). Tombol WHEP tersedia sebagai
  fallback. Terverifikasi: WHIP publish → `is_live=true`, HLS 200, WHEP
  menerima frame, stop → `ended` + HLS 404 + retry 200 + token lama ditolak.
- **Local stack:** `docker-compose.local.yml` menjalankan RustFS (S3), nginx TLS,
  Zitadel, Tuwunel, MediaMTX, gateway/worker dengan semua flag fitur `true`.
  Halaman demo ada di `/demo/` (`deploy/local/demo/`), Swagger di `/api/docs/`.
- **QC penuh:** `gofmt`, `go build`, `go vet`, `staticcheck` = 0 temuan;
  unit test + `-race` hijau; integration (shared/db, api-gateway, handlers) hijau
  dua kali berturut-turut di DB disposable yang sama; `sqlc generate` tanpa
  drift; Redocly Swagger **0 error / 0 warning** (53 path, 16 marketplace);
  `docker compose config -q` dan `nginx -t` OK; E2E Live/Shop/Chat nyata.
- **Known limitations:** browser harus mempercayai CA lokal dan `/etc/hosts`
  harus diarahkan ke 127.0.0.1; RTMP ingest v1 belum TLS. UI Element sudah
  diuji Playwright dan replay/VOD sudah tersedia (lihat update 2026-11-30 di
  atas). Jangan klaim smoke lokal sebagai production rollout.

---
## Fitur A — `/api/search` & `/api/feed/home` auth opsional + limiter gabungan (2026-11-26)

Branch `feat/anonymous-search-feed` (working tree, belum di-commit saat sesi ini).

- **Perilaku**: kedua endpoint keluar dari grup auth `/api` dan memakai `middleware.AuthenticateOptional` (K1) — tanpa header = anonim (timeline/hasil publik, `liked_by_me=false`, `is_owner=false`, akun privat tidak pernah muncul), token valid = hasil personal eksisting, token ADA tapi invalid = `401` fail-closed.
- **SQL NULL-aware**: `viewer_id` menjadi `sqlc.narg('viewer_id')::uuid` di `SearchUsers`, `SearchVideos`, dan `ListFeedVideos` (param `UserID` dihapus dari `ListFeedVideosParams`); `sqlc generate` dijalankan ulang.
- **Limiter gabungan** (K5): `middleware.NewRateLimitOptionalAuth` di `api-gateway/middleware/ratelimit_mixed.go` — key = user ID bila login, selain itu IP klien hasil resolusi trusted-proxy (K6): peer di `TRUSTED_PROXY_CIDRS` → `X-Real-IP` (utama) / `X-Forwarded-For` (fallback); peer tidak trusted → IP peer langsung, header diabaikan (anti-spoof). Env: `SEARCH_RATE_LIMIT_PER_MIN` (default 60, burst anonim 15), `FEED_RATE_LIMIT_PER_MIN` (default 120, burst anonim 40), `TRUSTED_PROXY_CIDRS` (dev default loopback + 172.16.0.0/12; **produksi: `127.0.0.1/32,::1/128,192.168.144.1/32`**). Env kosong/invalid → default, tidak crash.
- **Cache**: `Vary: Authorization` ditambahkan dengan `Header().Add` (bukan `Set`) agar `Vary: Origin` nginx tidak tertimpa (K8). Tidak ada `Cache-Control: public` di respons berisi presigned URL.
- **Anti-scraping**: offset cursor anonim ≤1000 (`maxAnonymousOffset`), `limit` tetap cap 50, `q` ≤100 char (K7).
- **Smoke test**: `scripts/smoketest/phase13_anonymous_read/` (pola phase11) — 7 kelompok assertion; butuh stack dev (postgres) via docker, belum dijalankan lokal tanpa docker.
- **Pelajaran**: (1) `sqlc.arg('viewer_id')` tidak nullable — pola NULL-aware harus `sqlc.narg(...)::uuid` dengan guard `IS NULL OR` agar baris tidak tereliminasi oleh perbandingan `<> NULL`; (2) limiter per-user eksisting (`NewRateLimitAuth`) tidak bisa dipakai untuk endpoint anonim karena melempar 401 tanpa user — key func gabungan harus jadi middleware terpisah yang di-install SETELAH `AuthenticateOptional` supaya user login di-key per user, bukan per IP; (3) `Vary` harus `Add` karena Echo/nginx bisa sudah menaruh `Vary: Origin`.
- **Prasyarat rilis (pemilik)**: branch `chore/pin-docker-subnet` (pin subnet `mokibox_backend` 192.168.144.0/20, gateway 192.168.144.1 di `docker-compose.ports.yml`) harus di-merge ke main dulu — `TRUSTED_PROXY_CIDRS` produksi bergantung pada pin ini. Cek tabrakan subnet sebelum down/up:
  `docker network ls -q | xargs docker network inspect --format '{{.Name}} {{range .IPAM.Config}}{{.Subnet}}{{end}}'`
  Down/up (tiga file compose) membuat ulang jaringan — API mati beberapa detik, jadwalkan jam sepi; JANGAN PERNAH `down -v`.
- **Swagger** (`api-gateway/docs/swagger.json`, di-embed via `docs.go`) memakai `"security": [{}, {"zitadelOAuth": []}]` untuk kedua operasi → image api-gateway WAJIB di-rebuild saat rilis.

State captured 2026-09-09, post domain-migration lokal (DOMAIN-MIGRATION-LOCAL-PROMPT.md).
Fase 10 + refactor-testability (PR #52) + PR #54 semua merged.

## Profile avatar upload — PR #72

- Backend menyediakan `POST /api/users/me/avatar/upload-intent` dan
  `POST /api/users/me/avatar/confirm` untuk upload langsung ke R2 privat.
- Format JPEG/PNG/WebP, maksimum 5 MiB (divalidasi saat confirm), dengan
  intent ber-expiry; avatar dapat dilihat publik termasuk dari akun privat.
- `avatar_key` aktif/pending disimpan terpisah dari `avatar_url` legacy.
  Update URL legacy, confirm, dan penghapusan akun menjadwalkan cleanup key.
- `PUT /api/users/me` mempertahankan avatar R2 jika klien mengirim balik
  presigned URL avatar milik user sendiri; upload baru tetap memakai
  upload-intent/confirm. Issue acceptance criteria: #73.
- Kontrak API, PRD, schema, dan LLD telah diperbarui. `make sqlc-gen`,
  `go test ./...`, `go vet ./...`, dan build gateway/worker lulus.
- PR untuk review: https://github.com/pratamaWahyuadi/mokibox/pull/72
- Dependency `golang.org/x/image/webp` dipakai untuk memeriksa format WebP
  aktual dari konten upload, bukan hanya mempercayai header `Content-Type`.
- **Deploy order:** apply `migrations/008_user_avatar_upload.sql` before
  deploying the avatar-aware gateway. The existing `make db-migrate` only
  applies `001_init.sql`; after `002_reconcile_users_grant.sql`, run
  `make db-migrate-avatar`. Migration numbers 003–007 remain reserved by the
  parity roadmap; avatar migration 008 is independent and can be applied now
  to the existing database. The auth middleware reads user rows containing
  the new avatar columns, so deploying the gateway first can break
  authenticated endpoints.
- **R2 orphan trade-off:** an upload-intent that is never confirmed leaves
  its pending object in R2 until another intent replaces it, an invalid
  confirm removes it, or the account is deleted. The reconciler scans avatar
  prefixes only for tombstoned users; it does not yet expire abandoned
  pending uploads for active users.
- **Upload limitations:** a presigned PUT URL can be reused until it expires,
  including after confirm; image dimensions are not currently bounded. The
  5 MiB byte limit and decoded format validation still apply at confirm.
- **Live smoke:** `scripts/smoketest/phase12_avatar` performs real HTTP
  upload/confirm/GET, R2 CORS preflight, DB state checks, and PUT echo
  validation twice. It has not been run here because this checkout has no
  `.env`, configured R2 credentials, or running compose services.
- PR #68 (search) tidak diubah; fitur avatar diajukan sebagai PR terpisah.

## Production deploy VPS (2026-09-10) — AKTIF (prompt 2 selesai)

> **DOMAIN TRIO SAAT INI (2026-11, keputusan user 2026-11-25):**
> backend `https://api.mokibox.my.id`, Zitadel
> `https://auth.mokibox.my.id`, frontend apex
> `https://mokibox.my.id`. Migrasi dari
> `mokiboxapi.binery.my.id` sudah live di VPS (vhost + DNS +
> TLS + R2 CORS origin + target webhook Zitadel baru
> `https://api.mokibox.my.id/api/webhooks/zitadel`).
> Referensi `*.binery.my.id` di bawah dan di dokumen
> riwayat (bagian 2026-09) adalah KONDISI LAMA — lihat
> juga bagian "Riwayat domain API (pre-2026-11)" di bawah.

MokiBox production live di VPS multi-tenant `43.157.227.130`,
repo `/www/wwwroot/mokibox`, **deploy dari branch `main`** (keputusan
user 2026-11-30). Riwayat: dulu memakai branch `deploy/aapanel`; branch
itu sudah tidak dipakai untuk deploy (VPS sudah di `main` sejak ~2026-11-24).

### Prosedur deploy (dari `main`)
Akses agent: SSH key `root@43.157.227.130:22` (alias lokal
`mokibox-vps`). Snapshot `docker ps` sebelum & sesudah — container
tenant lain tidak boleh berubah.
```
cd /www/wwwroot/mokibox
git fetch origin && git status --short     # working tree harus bersih (kecuali .env*)
git switch main && git pull --ff-only
F="-f docker-compose.yml -f docker-compose.override.yml -f docker-compose.ports.yml"
docker compose $F up -d --dry-run          # lihat apa yang akan di-recreate
docker compose $F build api-gateway transcoder-worker   # hanya kalau kode Go berubah
docker compose $F up -d api-gateway transcoder-worker
curl -s -o /dev/null -w '%{http_code}\n' https://api.mokibox.my.id/healthz   # 200
```
- Build multi-stage lama → jalankan via `nohup ... > /tmp/deploy.log 2>&1 &`.
- Memori host sempit (~2.4Gi available, tanpa swap): build satu
  service sekaligus, jangan paralel.
- Env var baru di `.env.example` → tambahkan ke `.env` VPS dulu
  (generate on-VPS, jangan lewat chat), lalu `up -d --force-recreate`.
- Migrasi DB (`migrations/`) forward-only, manual per file → cek dulu
  apakah ada file baru sejak deploy terakhir; apply SEBELUM recreate
  gateway (target `make db-migrate*` di Makefile, mis.
  `db-migrate-avatar`). `scripts/bootstrap_db.sh` hanya untuk role DB.
- Verifikasi 2026-11-30: HEAD `bcb5218` (PR #91), subnet
  `mokibox_backend` = 192.168.144.0/20 (PR #88) sudah aktif, dry-run
  tidak me-recreate apa pun; image gateway/worker dibangun 2026-11-24 —
  aman karena semua PR Go sejak itu (#82, #85, #86) sudah di-revert
  (#87, #89, #91), jadi tidak ada perubahan kode Go bersih.
- **Deploy 2026-11-30 (PR #92, #93, #95)** — HEAD `b12df7d`:
  migrasi 016 diterapkan 2x (idempoten), `.env` + `TRUSTED_PROXY_CIDRS=
  127.0.0.1/32,::1/128,192.168.144.1/32`, `SEARCH_RATE_LIMIT_PER_MIN=60`,
  `FEED_RATE_LIMIT_PER_MIN=120`; hanya `api-gateway` di-recreate
  (image `23a5b67d7277`; worker tidak berubah). Backup:
  `/root/mokibox-backups/20261130-deploy/` (pg_dump, .env, daftar
  tenant); rollback image: `mokibox-api-gateway:rollback-20261130`.
  Terverifikasi: search/feed anonim 200, token rusak 401, limiter per-IP
  (bucket terpisah antar IP), `Vary: Authorization`, 19 container tenant
  tidak berubah. BELUM: smoke authed (JWT test1) di prod.
- **Gotcha compose**: `api-gateway` memakai daftar `environment:`
  EKSPLISIT — env baru di `shared/config.go` WAJIB ditambahkan juga ke
  `docker-compose.yml`, kalau tidak nilai `.env` tidak sampai container
  (kasus PR #92 → fix #95). Cek: `docker inspect mokibox-api-gateway
  --format '{{range .Config.Env}}{{println .}}{{end}}' | grep <KEY>`.

### Topologi
- Edge: aaPanel nginx host (port 80/443) — `mokibox-nginx` TIDAK jalan
  di VPS (nginx service tidak di-up; gateway publish `127.0.0.1:8180:8080`).
  **Deploy compose di VPS memakai TIGA file eksplisit** (diverifikasi
  dari label `config_files` via `docker inspect`; file
  `docker-compose.prod.yml` TIDAK ADA di repo mana pun):
  `docker compose -f docker-compose.yml -f docker-compose.override.yml -f docker-compose.ports.yml up -d`
- Zitadel: sibling compose `zitadel-compose/` fresh instance
  (volumes bootstrap+postgres-data fresh), Traefik publish
  `127.0.0.1:8181:80`, deny-list DEFAULT (tanpa bypass dev).
- vhost aaPanel SAAT INI (2026-11): `api.mokibox.my.id` → 127.0.0.1:8180,
  `auth.mokibox.my.id` → 127.0.0.1:8181, apex `mokibox.my.id` → SPA
  MokiBox-web (HSTS max-age=63072000, X-Content-Type-Options,
  X-Frame-Options, Referrer-Policy; /callback 302). Riwayat vhost lama
  `mokiboxapi.binery.my.id.conf` (pre-2026-11) sudah dipensiunkan.
  Demo web DIHAPUS, digantikan Swagger UI `/api/docs`.
- TLS SAAT INI: cert per-domain via acme.sh DNS-01 (Cloudflare API
  token) — `api.mokibox.my.id`, `auth.mokibox.my.id`,
  `mokibox.my.id`, wildcard `*.mokibox.my.id` — di
  `/www/server/panel/vhost/cert/<domain>/{fullchain,privkey}.pem`,
  renewal otomatis (cron acme.sh). Riwayat: wildcard LE
  `*.binery.my.id` dipakai sebelum migrasi TLD.
  HTTP→HTTPS 301 aktif.
- DNS SAAT INI: `api`, `auth`, apex `mokibox.my.id` → VPS,
  DNS-only (grey). Riwayat: `mokiboxapi` A-record lama. Zitadel
  domain: `auth.mokibox.my.id` (migrasi dari `auth.binery.my.id`
  2026-09-24, fresh re-init Zitadel + re-provisioning penuh).

### Provisioning (Zitadel v4.16.0, script `scripts/zitadel-provision-prod.sh`)
- Script sekarang env-driven: `ZITADEL_DOMAIN` (default
  `auth.mokibox.my.id`), `API_BASE` (default
  `https://api.mokibox.my.id`) — redirect URI apps +
  endpoint webhook mengikuti `API_BASE`.
- Project mokibox + apps: `mokibox_web` (confidential BASIC),
  `mokibox_spa` (PKCE public), `mokibox_api` (JWT audience).
- Actions V2: target `mokibox-webhook` →
  `https://api.mokibox.my.id/api/webhooks/zitadel` (Opsi W,
  tanpa deny-list bypass), execution `user.deactivated`.
  Riwayat: target pre-2026-11 memakai `mokiboxapi.binery.my.id`.
- Test users test1/test2, password sesuai kontrak integration_test.sh
  (`MokiTest1-A`/`MokiTest2-B`, di-set via
  `POST /management/v1/users/{id}/password` + `noVerification:true`).
- Secrets di VPS `/root/mokibox-secrets/` (client secret, signing key,
  test passwords); .env prod `chmod 600` di repo dir.

### Verifikasi prod (semua hijau 2026-09-24)
- integration_test.sh **16 PASS × 2 run berturut-turut** di VPS
  (healthz, OIDC discovery issuer=https://auth.mokibox.my.id, headless login JWT,
  SPA PKCE, users/me, upload→transcode→READY→playlist 480p,
  feed exclusion, follow feed, webhook real user.deactivated
  (aggregateID), soft delete + cleanup).
- integration_test.sh diperbaiki: `ADMIN_LOGIN` domain update ke
  `zitadel-admin@zitadel.auth.mokibox.my.id` (commit 061f46d).
- R2 CORS origin SAAT INI: `https://api.mokibox.my.id`
  (ditambah saat migrasi 2026-11). Riwayat origin lama
  `https://mokiboxapi.binery.my.id` juga sempat terverifikasi
  (ACAO header muncul di presigned GET — lesson prompt-1 #8 closed).
- /api/users/me 401 envelope; anonymous video-GET 401
  (rate-limit middleware depan — DEViasi dari ekspektasi prompt
  "404 envelope"; bukan bug: rate limit auth-first, hardening SEC).
- Multi-tenant aman: 9 container tenant lain tak tersentuh;
  memori 4.3Gi/7.4Gi used, mokibox+zitadel ~450Mi total, no swap.
- Worker reconcile ticker jalan tanpa permission error (002 grant ok).

### Gotchas prod (live-verified)
- **login-client PAT TIDAK BISA management API** (403 AUTH-5mWD2);
  pakai sessionToken admin (session via login-client PAT +
  zitadel-admin login) — skill zitadel §5.9.6.
- **User search** = `POST /v2/users` (bukan /v2/users/search, 405);
  field `userId` bukan `id`.
- **Set password user existing** = `POST /v2/users/{id}/password`
  perlu efek pending-verification — v1
  `POST /management/v1/users/{id}/password` + `noVerification:true`
  yang live-works.
- **Zitadel domain migration** = fresh re-init WAJIB (domain ter-catat
  di eventstore DB; volume bootstrap+postgres-data harus dihapus).
  Admin login domain mengikuti external domain:
  `zitadel-admin@zitadel.<external-domain>`. integration_test.sh
  ADMIN_LOGIN harus disync.
- Container env beku: setelah update .env R2, WAJIB
  `docker compose ... up -d --force-recreate` (restart saja tidak
  reload env) — root cause itest run-2 403 massal.
- apt mirror Tencent internal tidak resolv dari publik; swap ke
  archive.ubuntu.com untuk install (ffmpeg/basenc/jq), lalu restore.
  jq 1.7.1 dipasang via static binary GitHub.
- acme.sh CF plugin pakai `CF_Token` (API token baru cfat_*),
  di-pass via stdin, tidak di-file.
- MCP ssh-mcp run/privileged/sftp tidak stabil di sesi ini
  (timeout 300s / tool-call promotion); SSH askpass dari laptop
  (`SSH_ASKPASS` + config password) lebih reliable.

### Security follow-up (WAJIB setelah sesi ini)
- **ROTASI password VPS ubuntu** — ter-expose di transcript sesi
  2026-09-10 (agent redaction gagal).
- **ROTASI/roll Cloudflare API token `cfat_...`** — pernah di-paste
  di chat oleh user.
- CF token ini punya Zone DNS Edit scope binery.my.id — simpan di
  password manager; acme.sh renewal di VPS butuh token aktif.


## Riwayat domain API (pre-2026-11) — Domain-asli lokal (2026-09-09)

> **[RIWAYAT]** Bagian ini mendokumentasikan kondisi saat itu:
> backend `mokiboxapi.binery.my.id`, auth `auth.binery.my.id`,
> frontend `mokibox.binery.my.id`. SAAT INI backend
> `api.mokibox.my.id`, Zitadel `auth.mokibox.my.id`, frontend
> `mokibox.my.id`. Domain trio binery di sini tidak lagi
> dipakai — jangan dijadikan referensi konfigurasi sekarang.

Domain trio (keputusan user 2026-09-04): backend
`mokiboxapi.binery.my.id`, auth `auth.binery.my.id`,
frontend `mokibox.binery.my.id`. Semua verifikasi hijau:

- `/etc/hosts`: `127.0.0.1` + `::1` untuk ketiga domain
  (AAAA record Cloudflare publik ada — TANPA `::1` entry,
  browser IPv6-preferring nyasar ke Cloudflare → error 1033;
  hapus/comment entry saat mulai tes prod).
- Zitadel re-init dengan `ZITADEL_DOMAIN=auth.binery.my.id`
  (HTTP-only, EXTERNALPORT=80). **WAJIB `docker volume rm`
  BUKAN cuma `zitadel_zitadel-bootstrap` tapi JUGA
  `zitadel_postgres-data`** — DB lama masih menyimpan instance
  lama (domain membeku di eventstore); tanpa itu up membawa
  kembali instance localhost. Admin baru:
  `zitadel-admin@zitadel.auth.binery.my.id` / `Password1!`.
- Re-provisioned: org+project MokiBox, apps mokibox_web
  (confidential/BASIC/JWT) + api_app + mokibox_spa
  (UserAgent/NONE/PKCE/devMode/JWT), test1/test2 users,
  Actions V2 target `http://mokiboxapi.binery.my.id/api/webhooks/zitadel`
  + executions user.deactivated/user.removed. Nilai baru semua
  di `.env` (client IDs, secret, signing key).
- integration_test.sh: 16 PASS / 0 FAIL **2x back-to-back**
  (rerun-ability terbukti).
- Webhook aggregateID verifikasi ulang di domain baru:
  log `aggregateID=test2, userID=admin` → tombstone test2 benar.
- HLS chain: master (2 variant, 480p+720p) → variant →
  segment R2 200 + `Access-Control-Allow-Origin:
  http://mokiboxapi.binery.my.id` (bucket CORS origin baru live).
- **Zero Go code changes** — semua via env/config, sesuai desain.

### Gotcha baru (jangan diulang di VPS)

1. **Actions V2 execution payload v4.16**: condition =
   `{"event":{"event":"user.deactivated"}}` — BUKAN
   `{"event":{"eventType":...}}` (skill §5.6 usang; diverifikasi
   dari proto source tag v4.16.0 `EventExecution.event`).
2. **Create user + password dalam satu call**: v1
   `POST /management/v1/users/human` MENGABAIKAN field password →
   user state 6 "not yet initialized" dan `POST .../password`
   ditolak. Yang benar: `POST /v2beta/users/human` dengan
   `{"password":{"password":"...","change_required":false}}`.
3. **Enum AddOIDCApp**: `responseTypes:[0]` = code (bukan 1;
   1 = id_token → implicit → unauthorized_client). Sama untuk
   `grantTypes:[0]`. Kalau salah create, PUT oidc_config bisa
   memperbaiki tanpa recreate (full payload, gotcha subset).
4. **/.well-known/openid-configuration tanpa port**: issuer
   `http://auth.binery.my.id` (EXTERNALPORT=80 dianggap default,
   tidak muncul `:80` di issuer) — cocok dengan `ZITADEL_ISSUER_URL`
   di `.env`.
5. **/etc/hosts butuh baris `::1` juga** (lihat atas) —
   getent/curl pakai IPv4 dulu, tapi browser modern happy-eyeballs
   bisa pilih AAAA publik.

### Runbook lengkap (domain-asli, menggantikan runbook *.localhost)

> CATATAN (2026-11-24): demo web (`deploy/demo/index.html`,
> `deploy/demo/config.js`, alias `/demo/`) sudah [DIHAPUS] dan
> digantikan Swagger UI di `/api/docs` — lihat bagian
> "Swagger UI + login Zitadel". Langkah yang menyebut demo
> di bawah disimpan sebagai riwayat saja.

1. Zitadel stack (`zitadel-compose/`, gitignored):
   - `.env`: `ZITADEL_DOMAIN=auth.binery.my.id`,
     `ZITADEL_EXTERNALPORT=80`, `ZITADEL_EXTERNALSECURE=false`,
     `ZITADEL_PUBLIC_SCHEME=http`, `PROXY_HTTP_PUBLISHED_PORT=8081`.
   - `docker-compose.override.yml` (deny-list narrower) tetap
     diperlukan untuk Actions V2 webhook ke Docker bridge.
   - Fresh init: down + `docker volume rm zitadel_zitadel-bootstrap
     zitadel_postgres-data` + up.
2. MokiBox compose: `docker compose up -d` — override auto-load:
   nginx local.conf (server_name domain-asli) + aliases
   domain-asli. [DIHAPUS] mount demo UI.
3. Provisioning: lihat "Domain-asli lokal" di atas + gotcha 1-3.
   Semua ID/secret/signing key → `.env`. [DIHAPUS] regen
   `deploy/demo/config.js`.
4. `bash scripts/integration_test.sh` — hostname sekarang
   env-driven (baca `API_BASE_URL`/`ZITADEL_ISSUER_URL` dari
   `.env`; ADMIN_LOGIN/ADMIN_PASS overridable env var).
5. [DIHAPUS] Demo UI browser `http://mokiboxapi.binery.my.id/demo/`
   — sekarang digantikan Swagger UI: `https://api.mokibox.my.id/api/docs`
   (riwayat saat runbook ini aktif: `mokiboxapi.binery.my.id`).

### Urutan deploy produksi (VPS, tiga-file compose)

1. **Backup**: `pg_dump` database + salinan `.env` (jangan
   di-commit, simpan di luar repo tree).
2. **Migrasi dulu** (sebelum build gateway baru — middleware auth
   membaca kolom baru): `psql ... -v ON_ERROR_STOP=1 -f
   migrations/00N_*.sql`. Migrasi 008_user_avatar_upload.sql sudah
   diterapkan di produksi 2026-11-24. Migrasi 003-007 dicadangkan
   roadmap parity (jangan diisi nomor lain).
3. **Build & recreate** (hanya service yang berubah):
   `docker compose -f docker-compose.yml -f docker-compose.override.yml -f docker-compose.ports.yml up -d --build --no-deps api-gateway transcoder-worker`
4. **Verifikasi**: `curl http://127.0.0.1:8180/healthz` → 200.


## Latest

- **Handler-testability refactor** (`refactor/handler-testability`,
  2026-09-07, branch dari main post-PR-#51): review Go idiomatic
  menemukan DI berhenti di middleware — 8 handler structs pegang
  concrete `*db.Queries`/`*sql.DB`, handler layer (~3.4k baris)
  punya 0 unit test. 3 batch, semua green:
  - `fix: [testability.1]` — **BUG PRODUCTION ditemukan via RED
    test**: `ClassifyError` map bare `NewAPIError` ke 500 (httpStatusFor
    cuma match sentinel; APIError tanpa cause → default 500). 10 call
    site validasi/size-error selama ini 500-with-correct-code. Fix:
    tabel `httpStatusForCode` di shared/errors.go (keputusan user
    Option A). Integration 16 PASS tidak pernah kena karena tidak
    pernah kirim payload invalid tersebut.
  - `refactor: [testability.1]` — tx.go (txRunner[T] + sqlTxRunner,
    bind-closure compile-time checked, NO `WithTx(tx).(T)` assertion),
    visibility.go (assertVideoOwnerOrVisible = owner bypass SEMUA;
    assertVideoReadyVisible = playlist mode NO owner bypass — dua mode
    eksplisit share sub-step), social.go → interfaces + 5 tx path via
    runner + parseAuthVideoParam return error (0 `_ =` discard),
    21 test. routes.go TIDAK berubah (constructor tetap terima concrete).
  - `refactor: [testability.2]` — queue.go (taskEnqueuer + asynqEnqueuer),
    video.go ConfirmUpload via runner (enqueue DI DALAM tx body —
    draft pertama sempat pindah ke post-commit, tertangkap self-review;
    TestConfirmUpload_EnqueueFailureRollsBack pin ini), account.go
    delete-cascade → deleteUserData + collectUserR2Keys (runner +
    enqueuer), exported DeleteUserData adapter untuk webhook.go
    (call site unchanged), TombstoneUser ErrNoRows → rollback+ack via
    errNoLocalUser sentinel. 14 test. Catatan: prompt bilang video.go
    tx x2; live hanya ConfirmUpload (DeleteVideo single-statement) —
    semua tx path aktual (7 total) via runner.
  - `refactor: [testability.3]` — user/user_follow (struct field R2/
    Queue/Cfg UNUSED dibuang; constructor signature tetap),
    notification/feed/video_detail/webhook → interfaces.
    **GetPlaylist TRAP resolved**: inline visibility →
    assertVideoReadyVisible, 2 behavior di-PIN test:
    non-READY 404 untuk owner sekalipun; private owner via JWT gagal
    IsFollowing(self,self) → 404 (owner harus pakai ?token= path).
    Webhook test pakai REAL actions.ComputeSignatureHeader. 21 test
    (total handler 56; grep assertions 0; integration 16 PASS).
- **PR #51 MERGED** (`a202fca`): playlist auth two-tier — root cause
  400-"CORS" di demo player (hls.js meneruskan Authorization header ke
  segment R2 presigned → SigV4 mismatch; fix = ?token= media token path
  + AuthenticateOptional fail-closed). Lesson di skill
  presigned-object-urls.
- **Fase 10 SELESAI.** `gh issue list --label phase-10 --state open` = kosong.
- **PR #47 `feature/phase-10-tests` MERGED** — unit tests (#29) + FFmpeg
  timeout-kill verification (#39) + 2 bug fix:
  - `9af74d3` phase-10.9: 7 file unit test (cursor/media-token/error-mapping/
    R2 guards/ffmpeg-args/auth-middleware) + UserStore interface refactor
    (consumer-side, `*db.Queries` tetap satisfy, `denyAllVerifier` TIDAK
    di-reintroduce)
  - `9385f16` fix phase-10.10: **markFailedDetached** — semua 4 call site
    `MarkVideoFailed` mewarisi task-ctx yang sudah deadline-exceeded saat
    timeout-kill → row stuck `PROCESSING:3` selamanya. Fix: fresh ctx 30s.
  - `8a4f62f` phase-10.11: runtime smoke `scripts/smoketest/phase10_timeout/`
    (24 PASS, rerun 2x) + `runffmpeg_test.go` (ffmpeg nyata dibunuh @1.01s)
  - `560f15e` phase-10.12: fixture = **sample.mp4 user** (repo root, untracked)
    + **budget self-calibrating** (ukur download R2 aktual → TRANSCODE_TIMEOUT
    = measured + 3s) — WiFi rumah membuat budget fixed tidak mungkin
  - `50e2bba` phase-10.13: `probe_kill_test.go` (ffprobe hang kill, FIFO
    deterministik) + fix `ProbeFile` menelan error asli (kill evidence hilang
    dari log)
- **PR #48 `feature/phase-10-hardening` MERGED** — security hardening (#31):
  - `9d7e3f6` phase-10.14: compose hardening **api-gateway** (read_only +
    cap_drop ALL + nnp + pids 200 + mem 512m) & **nginx** (drop 10 caps keep
    CHOWN/SETGID/SETUID/NET_BIND_SERVICE — attempt pertama drop CHOWN
    crash-loop; readonly + tmpfs + pids/mem) + **SECURITY.md** (audit table
    per-SEC dengan bukti, known limitations, reporting policy)
  - **Rotasi password dev live** (keputusan user): postgres superuser + 2 role
    DB + redis + media-token = `openssl rand`, ALTER live tanpa recreate
    volume, .env + DSN updated. Bukti: integration 16 PASS 2x (post-rotasi +
    post-hardening).
- **PR #49 `feature/phase-10-reconcile` MERGED** — R2 orphan reconciliation
  sweeper (#44):
  - `a13b87f` fix phase-10.15: **migrations/002_reconcile_users_grant.sql**
    — column-level GRANT SELECT (id, is_active, deleted_at) ON users TO
    tiktok_worker. Bug desain live: role worker restricted ke videos (SEC-03)
    → sweeper permission denied. Least privilege: username tetap `f` via
    has_column_privilege. **Production WAJIB apply migration 002 saat deploy.**
  - `730aafc` phase-10.16: `transcoder-worker/reconcile.go` (HandleReconcileTick
    + ticker goroutine di run()), sqlc `ListUsersEligibleForReconcile`,
    `R2Client.ListObjectsByPrefix`, env RECONCILE_INTERVAL=1h / _BATCH=100 /
    _DRY_RUN, `make reconcile-once[-dry]`, smoke 16-assertion
    (`scripts/smoketest/phase10_reconcile/run.sh`, 16 PASS 2x).

## Verification state (semua green saat wrap-up 2026-09-04)

```
go build ./... && go vet ./... && go test ./...   # exit 0 (11 test file)
bash scripts/integration_test.sh                   # 16 PASS / 0 FAIL
bash scripts/smoketest/phase10_timeout/run.sh      # 24 PASS / 0 FAIL, rerun 2x
bash scripts/smoketest/phase10_reconcile/run.sh    # 16 PASS / 0 FAIL, rerun 2x
grep assertions: pgx.ErrNoRows (code) = 0, pgxpool (code) = 0,
                 RouterDeps.SQLDB = 0, denyAllVerifier = 0
```

## Local E2E environment (aktif di VPS dev ini)

Password dev SUDAH dirotasi (bukan change-me-* lagi); integration test
tetap jalan karena semua kredensial dari .env.

Satu quirk baru: **setelah VPS reboot, nginx memegang stale DNS IP
api-gateway** → semua route 502 sampai `docker compose restart nginx`
(nginx resolve upstream sekali saat config load; gateway restart dapat
IP baru). Bukan bug MokiBox — dev-env quirk; dicatat juga di SECURITY.md
known limitations.

### Runbook lengkap (dari issue #30, tetap valid)

Cara menjalankan ulang oleh siapa pun:

1. Zitadel stack (sibling `zitadel-compose/`, gitignored):
   - `.env`: `ZITADEL_DOMAIN=auth.localhost`, `ZITADEL_EXTERNALPORT=80`,
     `ZITADEL_EXTERNALSECURE=false`, `PROXY_HTTP_PUBLISHED_PORT=8081`.
   - `docker-compose.override.yml` (copy dari
     `scripts/zitadel-override.example.yml`): narrows
     `ZITADEL_HTTPCLIENT_DENYLIST` supaya Actions V2 webhook bisa
     menjangkau 172.16.0.0/12 (Docker bridge).
   - `docker compose up -d` (first-init membuat instance fresh; admin
     default: `zitadel-admin@zitadel.auth.localhost` / `Password1!`).
2. MokiBox compose: `docker compose up -d` (docker-compose.override.yml
   auto-load: nginx local.conf + cross-network attach + aliases
   auth.localhost/api.localhost).
3. Zitadel provisioning (sekali): Project `MokiBox` + Web app
   (`mokibox_web`, redirect `http://api.localhost/callback`, BASIC auth +
   generate secret) + API app (`api_app`); set `accessTokenType=1` (JWT)
   via `PUT /management/v1/projects/{pid}/apps/{aid}/oidc_config`
   `{"clientId":"...","authMethodType":1,"accessTokenType":1}`; 2 human
   users test1/test2 + set password via
   `POST /management/v1/users/{id}/password`; Actions V2 target
   `http://api.localhost/api/webhooks/zitadel` + executions
   (user.deactivated, user.removed). Semua ID/secret/signing key → `.env`.
4. `bash scripts/integration_test.sh` — 16 assertions, exit 0 = all pass.

### Dua pola OIDC client (Web vs SPA) — pelajaran penting

| App | application_type | auth_method_type | Token exchange | Untuk |
|---|---|---|---|---|
| `mokibox_web` | 0 (Web) | 1 (BASIC) | client_secret_basic (confidential) | CLI/server-side test |
| `mokibox_spa` | 1 (User Agent/SPA) | 2 (NONE) | PKCE S256 murni, TANPA secret | production frontend browser |

Gotcha: **app tipe Web di Zitadel v4 selalu diperlakukan confidential** —
token endpoint menolak PKCE tanpa secret (`invalid_client: empty client
secret`) walau auth method NONE tercatat. Untuk client public (SPA/Native)
HARUS buat app dengan `application_type=1` (User Agent) atau 2 (Native)
+ `auth_methodType=2` (NONE). Enum v1: appType 0=Web, 1=UserAgent, 2=Native;
authMethodType 0=BASIC, 1=POST, 2=NONE (beda dari asumsi awal saya:
0 bukan NONE!). application_type tidak bisa diubah setelah create —
harus recreate app. `mokibox_spa` dibuat via
`POST /management/v1/projects/{pid}/apps/oidc` dengan
`appType:1, authMethodType:2, devMode:true, accessTokenType:1`
(client id: `389059418009960450`, disimpan di `.env` sebagai
`ZITADEL_SPA_CLIENT_ID`). Step 1b di integration_test.sh membuktikan
pola SPA end-to-end (login → JWT → api-gateway 200).

Catatan headless login (password grant TIDAK didukung Zitadel):
authorize → session v2 (login-client PAT + user password) →
`POST /v2/oidc/auth_requests/{id}` (Bearer login-client PAT) →
code → token (client_secret_basic). Fungsi `headless_login()` di
integration_test.sh adalah referensi implementasinya.


## Reconciliation sweeper — catatan operasional

- Cadence ticker 1h default (env `RECONCILE_INTERVAL`), batch 100 user/tick
  (`RECONCILE_BATCH`), dry-run via `RECONCILE_DRY_RUN=true` atau
  `make reconcile-once-dry`.
- Migration 002 HARUS dijalankan di production sebelum worker versi baru
  start (kalau tidak: sweeper error permission denied tiap tick — task
  akan retry terus; see lesson queue-settle di bawah).
- **Edge case by design (issue Out of Scope)**: user yang dihapus dari
  Zitadel tapi TIDAK PERNAHAH hit API → tidak ada row `users` sama sekali →
  TIDAK tersapu reconciler (butuh row tombstoned untuk masuk query).
  Orphan seperti ini tetap manual: `r2_list`/`ListObjectsByPrefix` + admin.
- Row korup (is_active=false tanpa deleted_at / sebaliknya) di-exclude query
  → admin manual, sesuai issue.
- Load test 1000 user TIDAK dijalankan bulk live (deviasi tercatat di PR #49
  body; struktur LIMIT+batch+tick-budget sudah bounded).

## Decisions & gotchas for prod-migration (fase berikutnya)

- **NEXT WINDOW**: `prompts/PROD-DOMAIN-MIGRATION-PROMPT.md` (untracked,
  ditulis sesi issue #30) — migrasi localhost → domain asli production.
  Eksekusi SETELAH fase 10 closed (sekarang sudah). Pertimbangan pindah
  OIDC provider juga ada di doc itu.
- **Production deploy checklist tambahan (dari fase 10)**:
  1. Jalankan `migrations/002_reconcile_users_grant.sql` (psql pipe).
  2. Regenerate SEMUA secret production (jangan reuse dev yang sudah
     dirotasi — dev values ada di .env lokal yang gitignored; production
     .env terpisah, generate fresh).
  3. Nginx production pakai `default.conf` (TLS + HSTS), BUKAN local.conf;
     override compose (docker-compose.override.yml) jangan ikut production.
  4. Worker + gateway + nginx compose hardening sudah di file — tidak ada
     langkah manual.
  5. Zitadel deny-list override (`ZITADEL_HTTPCLIENT_DENYLIST`) JANGAN
     dipakai di production (itu dev-only untuk Actions V2 webhook SSRF
     bypass — see SECURITY.md + skill zitadel §5.9.3).
- **Counter race** (carry-over fase 5-10): masih no-FOR-UPDATE di decrement.
  #44 reconciliation TIDAK menyelesaikan ini (beda masalah). Kalau mau
  fix, issue terpisah.
- **/healthz unreachable during verifier retry** (fase 9 limitation):
  kalau production mengalami issue, propose /healthz + /readyz split
  sebagai PR terpisah — jangan silent-fix.
- **Per-process rate limit**: single-VPS = satu gateway instance = OK.
  Kalau production scale >1 replica, butuh Redis-backed counter (catatan
  SECURITY.md).
- **No automated security scanning di CI** (trivy/dependabot) — kandidat
  issue follow-up.

## Lessons fase 10 (baru, untuk skill/handoff berikutnya)

1. **Terminal-state writes jangan mewarisi ctx yang bisa expired**
   (phase-10.10): semua write DB yang terjadi SETELAH kill-path harus pakai
   fresh context. Kelas bug sama dengan phase-10.13 (ProbeFile menelan
   error asli). General: "error/ctx asli harus survive sampai log".
2. **Budget fixed vs network variable** (phase-10.12): di uplink WiFi,
   budget hardcoded untuk pipeline yang menyentuh network tidak pernah
   stabil — ukur dulu, set budget = measured + margin.
3. **Task periodic idempotent TETAP bisa lintas-run** (reconcile smoke):
   task yang gagal duduk di asynq retry-set dan dieksekusi kapan syarat
   gagalnya hilang (grant applied) — meracing assertion run berikutnya.
   Smoke state-mutating harus settle queue (drain) sebelum seeding.
4. **Nginx upstream DNS di docker resolve sekali saat config load**
   — setelah gateway restart dapat IP baru, nginx tetap pakai IP lama
   sampai di-restart. VPS reboot = pasti kena. `docker compose restart nginx`.
5. **Column-level GRANT = least privilege yang tepat** untuk sweeper yang
   butuh baca tabel di luar scope role-nya (phase-10.15): grant hanya
   kolom yang dibaca query, PII tetap `f`.
6. **psql -q untuk INSERT..RETURNING di script**: command status
   ("INSERT 0 1") ikut ke stdout tanpa -q dan menggabung dengan value
   RETURNING; plus `tr -d '[:space:]'` untuk CR docker exec.

## Merged (state of main)

- PR #49 (`c7cddd0`) phase-10 sweeper — #44 closed
- PR #48 (`59162a0`) phase-10 hardening — #31 closed
- PR #47 (`60b426e`) phase-10 tests — #29, #39 closed
- PR #46 (`7e49f82`) fase-10 integration smoke — #30 closed (5 bug fix)
- PR #45 (`963cd7b`) fase-9 production wiring — #28 closed

## Alive Branches (JANGAN dijadikan basis)

- `feature/phase-10-tests|hardening|reconcile` — sudah merged, tip-nya
  merge commit. Branch dari `main` saja.

## Files touched fase 10 final (untuk referensi)

```
api-gateway/middleware/auth.go        UserStore interface (testability)
api-gateway/middleware/auth_test.go   11 test (mock verifier + stub store)
shared/{cursor,mediatoken,errors,r2,reconcile}_test.go
transcoder-worker/{ffmpeg_args,runffmpeg,probe_kill}_test.go
transcoder-worker/{transcode,ffprobe,reconcile}.go
migrations/002_reconcile_users_grant.sql
scripts/smoketest/phase10_timeout/    (sample.mp4 fixture + dynamic budget)
scripts/smoketest/phase10_reconcile/   (16-assertion E2E)
docker-compose.yml                     (gateway+nginx hardening, RECONCILE_* env)
SECURITY.md                            (audit per-SEC + limitations + policy)
```

## Issue #57 — GET /api/search (2026-10-04)

**What shipped:** `GET /api/search?q=<query>&type=<all|users|videos>&limit=<n>&cursor=<c>`
— search users and videos with offset-based cursor paging, type filter,
and validation. Endpoint mounted in the authenticated `/api` group in `routes.go`.

**Files touched:**

```
sqlc/queries/search.sql                  NEW — SearchUsers, SearchVideos (:many)
shared/db/search.sql.go                  GENERATED — make sqlc-gen
api-gateway/handlers/search.go           NEW — SearchHandler + handler + mapper + validation + pagination
api-gateway/handlers/search_test.go      NEW — 11 unit tests (happy, 401, empty-q, long-q, limit=0, limit-cap, type-filter, tombstone, pagination, rune-count, underscore)
api-gateway/routes.go                    MODIFIED — api.GET("/search", searchH.Search)
scripts/smoketest/phase11_search/main.go NEW — Real HTTP integration smoke test using real middleware.Authenticate & PostgreSQL (2x back-to-back PASS)
HANDOFF.md                               MODIFIED — this section
```

**Key Fixes & Refinements (from code review):**

- **SQL queries**:
  - Separated `query_pattern` (escaped for `ILIKE`) and `raw_query` (raw string for `LOWER(u.username) = LOWER($raw_query)`) so exact match ranking is preserved for queries with underscores/wildcards (e.g. `pratama_dev`).
  - `v.deleted_at IS NULL` to exclude soft-deleted videos.
  - `u.id = $viewer_id` added to private video visibility condition (owner can search own private videos).
- **Handler & Validation**:
  - `utf8.RuneCountInString` for exact 100-character length check.
  - `escapeSQLWildcards` helper to escape `%` and `_` SQL wildcards in user input.
  - `limit + 1` DB lookahead query to accurately omit `next_cursor` when results are exhausted (prevents false cursors).
  - Strict `strconv.Atoi` cursor parsing with max offset cap (100,000) to prevent int32 overflow.
- **Smoke test**:
  - Uses real `middleware.Authenticate` with a `stubTokenVerifier` for authentication testing (tests real route group wiring & 401 response).
  - Performs direct DB sanity check on seeded dataset before running HTTP assertions.
  - Removed hardcoded DB passwords; requires `DATABASE_URL` from environment.
  - Verifies 401 Unauthorized, 400 validation errors, tombstone exclusion, READY status filter, soft-deleted filter, private owner self-search, underscore exact match ranking, type filters, pagination (including next_cursor omission on last page), and non-null presigned URLs.
  - Runs **2x back-to-back PASS**.

**Deviations from issue:**
- Route registered in `routes.go` (`api.GET("/search", ...)`), following gateway architecture convention.
- Offset paging encoded via base64 `offset:<n>` cursor (issue recommended offset, cursor is an opaque wrapper).
- Video search does NOT exclude viewer's own videos (per issue spec: "user mencari kontennya sendiri itu wajar").

**Known Limitations (per issue):**

- Sequential scan `ILIKE '%...%'` — acceptable for current dataset. Add `pg_trgm` GIN index when users table exceeds ~50k rows.
- Offset paging — acceptable for short search result sets. Switch to keyset/rank paging if result sets grow large.
- Block filter (issue #10) not implemented — only self-exclusion on user search. TODO when block table lands.

**Verification:**

- `go build ./...` — 0 errors
- `go vet ./...` — 0 warnings
- `go test ./...` — all green
- `scripts/smoketest/phase11_search` — PASS 2x back-to-back



## Swagger UI + login Zitadel (pengganti demo web, 2026-11)

Demo web lama (`deploy/demo/index.html`) dihapus; dokumentasi API +
"coba langsung" digantikan Swagger UI:

- Docs di-serve gateway di `/api/docs` via `go:embed`
  (`api-gateway/docs/`: swagger.json, index.html,
  oauth2-redirect.html/js). **Spec dan HTML di-embed ke binary —
  setiap perubahan docs butuh rebuild image gateway**, bukan
  cukup restart.
- Login pakai Authorization Code + PKCE dengan SPA client docs
  (client ID tercatat di `api-gateway/docs/index.html`).
- Redirect URI yang harus terdaftar di Zitadel app:
  - lokal: `http://localhost/api/docs/oauth2-redirect.html`
  - produksi: `https://api.mokibox.my.id/api/docs/oauth2-redirect.html`
- Di dialog Authorize Swagger, **Auth Token Type harus JWT**
  (bukan default opaque) agar access token bisa dipakai
  api-gateway (audience ZITADEL_API_CLIENT_ID).
- Redirect URI ini harus terdaftar di Zitadel app docs; setelah
  migrasi API-domain 2026-11 ke `api.mokibox.my.id`, URI lama
  di app Zitadel perlu diganti/ ditambah (lihat migrasi infra).

## Pelajaran operasional baru (ringkas)

1. **nginx host aaPanel bisa mati sendiri** — kalau semua domain
   tiba-tiba down padahal container sehat, cek dulu service nginx
   aaPanel di host sebelum menyelidiki compose.
2. **Urutan migrasi-sebelum-gateway** — middleware auth membaca
   kolom baru; deploy gateway sebelum migrasi bisa mematikan semua
   endpoint authenticated (lihat deploy order PR #72).
3. **Verifikasi compose via `docker inspect`** — cara sahih memastikan
   file compose apa yang benar-benar dipakai container produksi:
   baca label `config_files`. Jangan percaya dokumen lama
   (docker-compose.prod.yml ternyata tidak pernah ada).
4. **Merge tanpa conflict tetap harus dites** — merge bersih tidak
   menjamin perilaku; jalankan build+test+smoke setelah merge
   sebelum klaim selesai.

## Next work (belum dikerjakan) — HANYA catatan analisis, belum implementasi

### a. Ubah username maksimal sekali per 7 hari — ✅ TERIMPLEMENTASI (Fitur B, migrasi 016)

Catatan historis analisis di bawah dipertahankan; status kini:

- Kolom `users.username_changed_at TIMESTAMPTZ NULL` + unique index
  `uq_users_username_lower (lower(username))` ditambahkan oleh
  `migrations/016_username_change.sql` (rencana awal menamai 009;
  nomor 009-015 pernah dipakai migrasi DM E2EE yang sudah di-revert —
  jangan dipakai ulang). **Migrasi 016 wajib diterapkan SEBELUM gateway baru
  naik** — pelajaran yang sama dengan fase avatar (schema-first).
- **Keputusan GRANT tunggal (K12): TIDAK ADA GRANT baru.** `tiktok_api`
  sudah punya UPDATE table-level dari `001_init.sql` (ALTER DEFAULT
  PRIVILEGES); `tiktok_worker` sengaja tidak boleh membaca kolom username
  (pola column-level `002_reconcile_users_grant.sql`). Verifikasi
  operator setelah migrasi:
  `SELECT has_column_privilege('tiktok_api','users','username_changed_at','UPDATE');`
  → harus `t`.
- Validasi: 3–30 karakter, charset `a-z0-9._`, tanpa titik awal/akhir/
  berurutan, reserved words (`admin, support, mokibox, api, me, system,
  root, official, help, security`), awalan `deleted_` dilarang
  (namespace tombstone `TombstoneUser`). Programatik di handler
  (`changeUsernameRules`, `handlers/user.go`) + tag validator dasar.
- Error code baru di `shared/errors.go`: `USERNAME_CHANGE_COOLDOWN`
  (429, dengan header `Retry-After` dan detail `next_change_at` — semua
  dihitung dari waktu DB) dan `USERNAME_TAKEN` (409, SQLSTATE 23505).
- Cooldown atomik: satu `UPDATE` bersyarat `UpdateUsername` (sqlc) yang
  memakai `now()` database + `RowsAffected`; read-only
  `GetUsernameChangedAt` hanya untuk membedakan 404 vs 429 setelah
  update nihil. Cooldown tidak terkonsumsi bila username baru sama
  dengan yang sekarang (ditolak sebelum menyentuh store).
- Snapshot username di payload notifikasi lama TIDAK di-rewrite —
  acceptable (keputusan K8, konsisten pola snapshot existing).
- **Dokumen sudah diperbarui**: `planning/04_api_contracts.md` (klaim
  immutable dihapus), `planning/03_schema.md` (kolom + index), 
  `SECURITY.md`, dan swagger.json (`SelfUserProfile` vs `UserProfile`
  — `username_changed_at` hanya di endpoint self, K11).
- Smoke test: `scripts/smoketest/phase14_username_change`.

Temuan kode (fakta historis saat analisis, sebelum implementasi):

- Kolom: tabel `users` belum punya penanda waktu perubahan username.
  Dibutuhkan mis. `username_changed_at TIMESTAMPTZ NULL` — NULL = belum
  pernah ganti (boleh ganti kapan pun).
- Nomor migrasi kosong berikutnya: **009** (keputusan user:
  003–007 dicadangkan roadmap parity, 008 terpakai avatar —
  fitur username memakai `009_username_change.sql` atau serupa).
- GRANT: role DB `tiktok_api` harus bisa UPDATE kolom baru itu;
  ikuti gaya column-level GRANT seperti `migrations/002_...sql`
  dan `008_user_avatar_upload.sql`.
- Validasi yang ada sekarang (`handlers/user.go` + validator):
  format + unique case-insensitive via constraint/index unique;
  belum ada daftar kata terlarang (reserved words: "admin",
  "mokibox", dll.) — perlu daftar eksplisit.
- Efek ke payload notifikasi: beberapa payload notifikasi menyimpan
  snapshot username (mis. follow) — username lama bisa "membeku"
  di notifikasi lama; dokumen harus menyatakan ini acceptable
  atau read-time join harus dilakukan.
- Respons error saat belum 7 hari: butuh error code baru
  (mis. USERNAME_CHANGE_COOLDOWN) + mapping status di
  `shared/errors.go` — jangan reuse 400 generik tanpa code.
- **Peringatan inkonsistensi dokumen**: dokumen saat ini (UserProfile
  di `planning/04_api_contracts.md`, PRD, dan deskripsi PUT
  /users/me di swagger.json) menyatakan username immutable.
  Implementasi fitur ini WAJIB mengubah tiga dokumen itu juga.

### b. Search & feed tanpa access token (anonim)

Temuan kode:

- `routes.go`: seluruh grup `/api` dipasang
  `middleware.Authenticate` + rate limiter auth-first. Produksi
  punya bukti log "rate limit requires authenticated user".
- `middleware/auth.go`: **AuthenticateOptional sudah ada** (dipakai
  playlist `?token=` path, fail-closed: header absent → anonim,
  header present tapi invalid → 401). Bisa langsung dipakai.
- `middleware/ratelimit.go`: limiter identitas-user (`NewRateLimitAuth`)
  menolak user anonim. Untuk anonim perlu limiter berbasis IP —
  pola referensi `NewRateLimitWebhook` (by-IP) ada; risiko:
  `c.ClientIP()` bisa di-spoof kalau trusted-proxy tidak benar
  (aaPanel nginx → gateway; pastikan X-Forwarded-For diset dan
  dipercaya hanya dari loopback).
- Visibilitas anonim (`visibility.go`): hanya video publik +
  status READY + owner aktif; aturan ini tidak perlu diubah,
  cukup pastikan viewer nil ditangani.
- Nilai field viewer-dependent untuk anonim: `liked_by_me=false`,
  `is_owner=false`, `is_following=false` (jangan null — konsisten
  dengan tipe non-nullable di kontrak).
- Dampak swagger.json: security global berlaku ke semua operasi;
  endpoint anonim baru butuh `security: []` per-operasi
  (`/api/search`, `/api/feed/home`), dan `planning/04_api_contracts.md`
  harus ikut.
- Risiko: scraping/abuse anonim — rate limit IP + pertimbangkan
  batas page-size/cursor ketat untuk anonim.

File yang perlu diubah nanti: `api-gateway/routes.go`,
`api-gateway/middleware/ratelimit.go`,
`api-gateway/middleware/auth.go` (kalau perlu varian optional),
`api-gateway/handlers/search.go`, `api-gateway/handlers/feed.go`,
`api-gateway/docs/swagger.json` (sekalian hapus `VIDEO_NOT_READY`
dari daftar contoh error code — keputusan user: dibiarkan di PR
cleanup, dibersihkan saat fitur ini mengubah spec),
`planning/04_api_contracts.md`.

Usulan tes: unit test rate-limiter by-IP untuk request tanpa auth;
unit test handler search/feed dengan viewer nil; integration
smoke: GET /api/search + /api/feed/home tanpa Authorization → 200
dengan liked_by_me=false; header invalid tetap 401 (fail-closed);
akun privat tidak muncul untuk anonim.

## Video download (#121, deploy note)

- Deploy order: apply `migrations/020_video_downloads.sql` (as postgres role) before rolling api-gateway/transcoder-worker.
- Env: `DOWNLOAD_URL_TTL` (default `5m`), `DOWNLOAD_RATE_LIMIT_PER_HOUR` (default `20`).
- Backfill video READY lama yang belum punya artefak: `go run ./scripts/backfill_downloads --dry-run` lalu tanpa `--dry-run` (idempoten).
- Endpoint: `GET /api/videos/:id/download` (auth, presigned R2 GET + `Content-Disposition` attachment, rate limit per-user), `PATCH /api/videos/:id/download-permission` (owner). `can_download` muncul di VideoObject/UserVideoItem; `allow_download` hanya untuk owner.
- Semantik: 200/401/404/403 DOWNLOAD_DISABLED/409 DOWNLOAD_NOT_READY; tidak ada `downloads_count`; tidak pernah bocor `r2_key`/source.

## Outbox cleanup R2 (#140)

`marketplace_cleanup_outbox` juga dipakai hapus akun (artefak `downloads/<video_id>/`).
Pengirimannya jalan di api-gateway walau `MARKETPLACE_ENABLED=false`.

## Admin role + audit (`feat/admin-role`)

Satu admin permanen, tidak ada API promosi/demosi role. Sumber kebenaran:
`users.role='admin'` + unique partial index `idx_users_single_admin`
(migration `023_admin_role.sql`), jadi hanya satu baris `role='admin'` yang
bisa ada. Admin di-seed manual lewat SQL; user harus login sekali dulu agar
baris lokalnya sudah dibuat oleh get-or-create.

### Seed admin (sekali per environment)

```sql
-- Cek dulu baris user-nya ada.
SELECT id, username, role FROM users WHERE username = '<admin_username>';

-- Promosikan. Unique index menolak jika sudah ada admin lain.
UPDATE users SET role = 'admin' WHERE username = '<admin_username>';
```

Recovery jika akun admin lama hilang/tombstoned: turunkan dulu role admin
lama (`UPDATE users SET role='user' WHERE id='<old_admin_id>';`), baru
promosikan pengganti. Index sengaja tidak mengecualikan tombstone supaya
tidak pernah ada dua akun admin aktif sekaligus.

### Endpoint admin

Semua route ada di group `/api/admin` dengan middleware `RequireAdmin`
(JWT valid + `role='admin'`); non-admin mendapat `403 FORBIDDEN`.

| Method | Path | Deskripsi |
|--------|------|-----------|
| DELETE | `/api/admin/videos/:id` | Hapus video siapa pun (tombstone + cleanup R2 24 jam) → 204 |
| DELETE | `/api/admin/comments/:id` | Hapus komentar + seluruh subtree → 204 |
| GET | `/api/admin/users/:id` | Profil user unfiltered (termasuk tombstone) + follower/following count |
| GET | `/api/admin/users/:id/videos` | Semua video user, termasuk status DELETED/PROCESSING/FAILED |
| GET | `/api/admin/videos/:id` | Detail video unfiltered (termasuk R2/HLS key) |
| GET | `/api/admin/comments/:id` | Detail komentar unfiltered + author |

Hapus video memakai jalur yang sama dengan owner: `MarkVideoDeleted` lalu
`cleanup:video` delay 24 jam; jika queue sedang down, tombstone tetap
tersimpan dan worker melakukan re-enqueue sendiri. Hapus komentar berjalan
dalam satu transaksi bersama penurunan `videos.comments_count` dan audit.

### Audit log

`admin_audit_log` menyimpan `actor_user_id` (nullable untuk aksi sistem),
`actor_type` (`admin`/`system`), `action` (`video.delete`,
`comment.delete`), `target_type`, `target_id`, dan `metadata` JSONB
(owner/video/subtree). Mutasi dan audit commit bersama; kegagalan audit
membatalkan aksi agar tidak ada delete tanpa jejak.

### Moderasi live chat

`roleFor` mengembalikan `moderator` dan `canModerate` selalu true untuk
admin, sehingga admin bisa hapus pesan dan ban/unban chat di stream mana
pun tanpa menjadi host. Pesan admin tidak pernah dilabeli `host`.

### Client-facing

`GET /api/users/me` mengembalikan `is_admin` supaya UI bisa menampilkan
menu admin. `DELETE /api/users/me` menolak admin dengan `403 FORBIDDEN`
agar satu-satunya akun admin tidak bisa terkunci lewat API.

### Deploy

1. Terapkan `migrations/023_admin_role.sql` sebelum roll gateway.
2. Login sebagai calon admin sekali, lalu jalankan seed SQL di atas.
3. Verifikasi `GET /api/users/me` → `is_admin: true`; akun non-admin `false`.
4. Smoke test endpoint admin dan cek baris baru di `admin_audit_log`.

## Account bans (`feat/account-bans`)

Ban akun menyembunyikan konten tanpa menghapusnya. Sumber kebenaran ada di
baris `users`: `banned_at`, `banned_until` (NULL = permanen), `ban_reason`,
dan `ban_id` (migration `024_account_bans.sql`). Predikat SQL
`user_is_banned(banned_at, banned_until)` dipakai di semua query publik,
jadi ban kedaluwarsa otomatis berlaku lagi tanpa job apa pun. Constraint
`chk_users_ban` menjaga kombinasi kolom tetap konsisten.

### Semantik

- Ban sementara: `duration_hours > 0`; setelah `banned_until` lewat, akun
  dan kontennya otomatis terlihat kembali.
- Ban permanen: `duration_hours` dihilangkan/NULL; tetap tersembunyi sampai
  admin unban atau appeal diterima (PR 3).
- Ban ulang selalu membuat `ban_id` baru; periode lama digantikan.
- Admin (`role='admin'`) tidak bisa dibanned dan tidak bisa menghapus akun
  sendiri lewat API.
- Akun yang dibanned tetap boleh `GET /api/users/me`, `DELETE /api/users/me`,
  `GET /api/users/me/ban`, dan `POST /api/users/me/ban-appeal`; semua request
  terautentikasi lain mendapat `403 ACCOUNT_BANNED`.
- Account deletion saat banned tetap diizinkan dan bersifat permanen
  (konten dihapus, jadi pemulihan otomatis tidak berlaku lagi).

### Yang disembunyikan

- Feed, search, hashtag, video detail, share page/thumbnail, playlist, dan
  daftar video user: video milik akun banned tidak muncul; profil publik
  dan `GET /api/users/:id/videos` menjadi `404`.
- Komentar: komentar akun banned menjadi tombstone `{id, video_id,
  parent_id, created_at, deleted: true}` tanpa konten/author. ID dan
  `parent_id` dipertahankan supaya reply tetap terlihat dan
  `videos.comments_count` tidak berubah.
- Live: stream host banned tidak muncul di list/detail; riwayat chat pesan
  author banned dirender sebagai tombstone `{id, deleted: true}`.
- Marketplace: listing, favorite, contact, report, dan DM ke akun banned
  ditolak/disembunyikan; daftar follower/following memfilter akun banned.
  DM mutual-follow dan target device juga menolak akun banned.
- Admin read endpoints tetap unfiltered supaya admin bisa memoderasi konten
  yang tersembunyi.

### Endpoint admin

| Method | Path | Deskripsi |
|--------|------|-----------|
| POST | `/api/admin/users/:id/ban` | Ban akun; body `{"reason": "...", "duration_hours": 24}`; `duration_hours` NULL/omitted = permanen → `200` |
| DELETE | `/api/admin/users/:id/ban` | Cabut seluruh periode ban (termasuk yang sudah expired) → `204` |

Respons ban berisi `user_id`, `ban_id`, `reason`, `banned_at`,
`banned_until`, dan `warnings`. Setelah ban commit, gateway menghentikan
live stream host (`live_streams_not_stopped` bila gagal) dan memutus semua
koneksi Centrifugo user (`chat_disconnect_failed` bila gagal). Kegagalan
side effect tidak membatalkan ban; status tetap `200` + warning karena ban
sudah durable dan menghapusnya kembali justru membuka konten.

`GET /api/users/me/ban` mengembalikan `is_banned`, `ban_id`, `reason`,
`banned_at`, dan `banned_until` (NULL untuk permanen) bagi pemilik akun.

### Cache publik

Video detail, share page, dan share thumbnail anonim memakai
`Cache-Control: public, max-age=0, must-revalidate` + `Vary: Authorization`
(sebelumnya `max-age=60`/`max-age=3600`). Revalidasi wajib membuat ban
langsung terlihat; URL presigned R2/HLS yang sudah diterbitkan tetap valid
sampai expiry masing-masing.

### Audit

Aksi `user.ban` dan `user.unban` masuk `admin_audit_log` dalam transaksi
yang sama dengan perubahan baris `users`. Metadata menyimpan `ban_id`,
reason, `banned_until`, durasi, serta data periode lama saat unban.

### Deploy

1. Terapkan `migrations/024_account_bans.sql` sebelum roll gateway.
2. Roll `api-gateway`; tidak ada env baru.
3. Uji ban/unban dengan akun non-admin seperti pada `VPS-CHECKLIST.md` §10.

## Ban appeals (`feat/ban-appeals`)

Pengguna yang dibanned bisa mengajukan satu appeal per periode ban.
Sumber kebenaran ada di tabel `ban_appeals` (migration
`025_ban_appeals.sql`), dengan `ban_id` dari periode ban sebagai kunci
unik: setiap ban baru selalu membuat `ban_id` baru, sehingga tiap periode
punya satu kesempatan appeal.

### Status dan siklus hidup

- `open` — appeal baru dikirim, menunggu review admin.
- `accepted` — admin menerima; ban dicabut dalam transaksi yang sama.
- `rejected` — admin menolak; ban tetap berlaku.
- `closed` — ban berakhir tanpa keputusan appeal (ban sementara
  kedaluwarsa, admin unban manual, atau akun dihapus).
- `superseded` — admin membanned ulang saat appeal periode lama masih
  `open`; appeal lama digantikan periode ban baru.

Janitor `runBanAppealJanitor` berjalan di api-gateway tiap menit (worker
DB role tidak punya akses ke `users`) dan menutup appeal `open` yang
ban-nya sudah tidak aktif. Unban manual menutup appeal `open` untuk
`ban_id` lama di transaksi yang sama. Account deletion menghapus semua
appeal milik user di transaksi cascade-nya.

### Endpoint pengguna (ban-exempt)

- `POST /api/users/me/ban-appeal` — body `{"message":"..."}` (wajib,
  maksimal 2000 karakter). `201` berisi `id`, `ban_id`, `status`,
  `message`, `created_at`.
  - Akun tidak sedang dibanned / pesan kosong → `400 VALIDATION_ERROR`.
  - Sudah pernah appeal untuk periode ban ini → `409 APPEAL_CONFLICT`
    (unique index `idx_ban_appeals_ban`).
- `GET /api/users/me/ban` menyertakan field `appeal` (appeal terbaru
  untuk periode ban aktif) atau `null` bila belum ada.

### Endpoint admin

| Method | Path | Deskripsi |
|--------|------|-----------|
| GET | `/api/admin/ban-appeals` | Daftar appeal unfiltered; filter `?status=`, paginasi `limit`/`cursor` |
| GET | `/api/admin/ban-appeals/:id` | Detail appeal + username/display_name |
| POST | `/api/admin/ban-appeals/:id/review` | Body `{"action":"accept"\|"reject","reason":"..."}` |

Review hanya bisa untuk appeal berstatus `open`; status lain mendapat
`409 APPEAL_CONFLICT`. `accept` mengubah status menjadi `accepted` dan
memanggil `UnbanUser` dalam transaksi yang sama; `reject` menyimpan alasan
dan membiarkan ban aktif. Keduanya menulis audit `appeal.accept` /
`appeal.reject` dengan `target_type='ban_appeal'` dan metadata `user_id`,
`ban_id`, `review_reason`, `unbanned`.

### Deploy

1. Terapkan `migrations/025_ban_appeals.sql` sebelum roll gateway.
2. Roll `api-gateway`; tidak ada env baru dan janitor langsung aktif.
3. Verifikasi alur appeal seperti pada `VPS-CHECKLIST.md` §11.
