# Demo Lokal MokiBox — Live, Shop, Chat E2EE

Panduan ini untuk mencoba ketiga fitur **di komputer ini saja** (bukan VPS,
bukan production). Semua data demo tersimpan lokal di Docker volume.

---

## 1. Yang perlu disiapkan (sekali saja)

### a. Arahkan domain demo ke komputer ini

Jalankan di terminal, dari folder proyek:

```bash
sudo bash scripts/local/hosts.sh add
```

Cek berhasil:

```bash
getent hosts api.mokibox.my.id
# harus menampilkan 127.0.0.1
```

> Tanpa langkah ini, browser akan membuka situs production (VPS), bukan demo
> lokal.

### a2. Buat sertifikat lokal (sekali saja, bila `deploy/local/certs/` belum ada)

```bash
bash scripts/local/make-certs.sh
```

Script membuat CA proyek + sertifikat untuk `api.`, `auth.`, `chat.`, `live.`,
dan `minio.mokibox.my.id` (butuh `mkcert` terpasang). Folder `deploy/local/certs/`
di-ignore git.

### b. Percayai sertifikat lokal (CA proyek)

Sertifikat demo ditandatangani oleh CA di `deploy/local/certs/ca/rootCA.pem`.
**Penting:** `mkcert -install` saja bisa membuat CA *baru* yang berbeda,
sehingga Firefox tetap menolak. Cara paling mudah:

1. **Tutup semua jendela Firefox.**
2. Jalankan:

```bash
bash scripts/local/trust-ca.sh
```

Script akan memasang `certutil` bila perlu (minta kata sandi sudo), lalu
mengimpor CA proyek ke Firefox/Chrome. Setelah selesai, buka lagi Firefox.

Jika tidak ingin memakai script, impor manual di Firefox:

1. Buka **Settings → Privacy & Security → Certificates → View Certificates**.
2. Tab **Authorities → Import**.
3. Tekan **Ctrl+L**, tempel:
   `<folder-proyek>/deploy/local/certs/ca/rootCA.pem`
   lalu Enter.
4. Centang **Trust this CA to identify websites** → OK.
5. Tutup semua jendela Firefox dan buka lagi.

Cek: buka `https://api.mokibox.my.id/healthz` — harus muncul `ok` tanpa
peringatan sertifikat. `bash scripts/local/check.sh` juga akan menampilkan
apakah CA sudah dipercaya browser.

### c. Nyalakan semua layanan

```bash
docker compose -f docker-compose.yml -f docker-compose.local.yml --profile live-chat up -d --build
```

> **Live chat (Centrifugo) opsional.** Profile `live-chat` menyalakan container
> `redis-centrifugo` + `centrifugo`. Gateway juga hanya mendaftarkan route chat
> bila `.env` berisi `LIVE_CHAT_ENABLED=true` **dan** secret Centrifugo
> (`CENTRIFUGO_API_KEY`, `CENTRIFUGO_TOKEN_SECRET`, `CENTRIFUGO_REDIS_PASSWORD`;
> lihat `.env.example`). Tanpa itu, gateway tetap start dengan chat nonaktif.

Tunggu 1–3 menit (build pertama lebih lama). Cek status:

```bash
docker compose -f docker-compose.yml -f docker-compose.local.yml --profile live-chat ps
```

Semua service harus `Up` / `healthy`. Jika ada yang restart, lihat log:

```bash
docker compose -f docker-compose.yml -f docker-compose.local.yml --profile live-chat logs --tail=50
```

### d. Cek cepat kesiapan (opsional, tanpa sudo)

```bash
bash scripts/local/check.sh
```

Script ini memeriksa `/etc/hosts`, sertifikat, semua container, endpoint
HTTPS, halaman demo, Swagger, dan data demo. Hasil yang diharapkan:

```
HASIL: 34 OK, 0 GAGAL, 0 CATATAN
STATUS: SIAP DEMO
```

Jika muncul `[CATAT] belum dijalankan: sudo bash scripts/local/hosts.sh add`,
jalankan langkah 1a dulu.

---

## 2. Buka halaman demo

**https://api.mokibox.my.id/demo/**

Klik **Login dengan Zitadel**, lalu pakai salah satu akun tes:

| Akun  | Password      |
|-------|---------------|
| test1 | `MokiTest1-A` |
| test2 | `MokiTest2-B` |

Untuk mencoba dua akun sekaligus (mis. penjual + pembeli), gunakan jendela
**Incognito/Private** atau dua profil browser.

Ingin diakses dari **laptop lain di Wi-Fi yang sama**? Ikuti `TEMAN-LAN.md`
(atur hosts + impor CA di laptop teman).

**Kalau WiFi-nya berbeda:** alamat LAN (`192.168.x.x`) tidak bisa dipakai.
Demo hanya bisa diakses lewat VPS/domain publik atau tunnel yang sengaja
diaktifkan. Jika Anda pindah ke WiFi lain dan teman memakai **WiFi yang sama
persis** dengan Anda, akses masih bisa selama IP laptop Anda yang baru sudah
ditulis di `/etc/hosts` laptop teman dan tidak ada AP isolation.

---

## 3. Demo Live Streaming

1. Buka menu **📡 Live Streaming**.
2. Klik **Buat Stream Baru**.
3. Klik **🎥 Mulai Live dari Kamera (WHIP)** → izinkan akses kamera.
4. Dalam beberapa detik status berubah menjadi **🔴 TAYANG** dan video muncul
   di panel kanan (HLS otomatis).
5. Klik **⛔ Stop Stream Ini** untuk mengakhiri.
6. Tunggu 1–3 detik, lalu klik **▶ Putar Replay Stream Ini**. Replay adalah
   rekaman MP4 yang disimpan MediaMTX selama **24 jam**. Stream yang sudah
   berakhir juga tetap muncul di daftar **Stream saya** dengan tombol
   **▶ Replay**.

**Jika kamera tidak terdeteksi** (`Kamera ditolak: The object can not be found
here`), itu masalah perangkat — bukan aplikasi. Gunakan tombol
**🎬 Demo Live tanpa Kamera**: halaman akan menyiarkan video sintetis 640x480
lewat jalur WHIP yang sama, sehingga HLS/WHEP tetap bisa didemokan.

Catatan:

- Jika HLS belum muncul, tunggu 2–5 detik lalu klik **▶ Tonton via HLS** lagi.
  Permintaan HLS pertama memang membuat muxer dan bisa transient.
- Jika browser tidak mendukung H264, halaman otomatis memakai **WHEP**
  (WebRTC). Tombol **▶ Tonton via WebRTC (WHEP)** juga bisa dipakai kapan saja.
- HLS live memang **404 setelah stop**. Untuk menonton ulang gunakan
  **Replay MP4**, bukan tombol HLS. Jika replay belum muncul, tunggu beberapa
  detik sampai segmen rekaman selesai ditulis lalu klik lagi.
- Alternatif OBS: pakai **RTMP URL** + tempel `?token=<publish_token>` dari
  halaman demo. HLS tetap bisa ditonton.

Yang sudah diuji otomatis: WHIP/RTMP publish → `is_live=true` → HLS 200 →
WHEP menerima frame → stop → `ended`, HLS 404, retry stop 200, token lama
ditolak, dan rekaman tersedia melalui `/playback/list` + `/playback/get`.

### Demo Live Chat (Centrifugo)

Aktifkan dengan `LIVE_CHAT_ENABLED=true` dan secret `CENTRIFUGO_*` di `.env`,
lalu jalankan stack dengan `--profile live-chat` seperti langkah 1c. Panel chat
ada di bagian bawah halaman **Live Streaming** setelah memilih stream.

1. Buka stream di jendela biasa (login `test1` sebagai host) dan di jendela
   Incognito (tanpa login sebagai tamu). Tamu bisa membaca, tetapi input kirim
   terkunci.
2. Login `test2` di jendela kedua. Kirim pesan dari kedua akun; pesan muncul
   realtime tanpa refresh.
3. Sebagai host, klik **hapus** pada pesan untuk melihat tombstone, atau klik
   **ban** pada pesan untuk mem-ban penulisnya sekaligus menghapus semua
   pesannya di stream itu. Kirim dari akun yang dibanned harus gagal (403).
4. Stop stream; panel chat langsung read-only dan menampilkan event
   `stream_ended`. Reload halaman tetap menampilkan history dari PostgreSQL.

---

## 4. Demo Shop / Marketplace

1. Buka menu **🛒 Shop / Marketplace**.
2. Isi form **Buat Listing** (judul, deskripsi, kategori, harga, kota,
   kondisi), pilih foto, lalu klik **Buat Listing + Upload Foto**.
3. Foto di-upload langsung ke RustFS (S3 lokal) dan tampil di hasil **Browse**.
4. Coba cari/filter, lalu klik **♥ Favorite**.
5. Login sebagai akun lain (incognito), cari listing tadi, klik
   **💬 Contact Seller**.

Contact Seller membuat *grant* yang mengizinkan DM dua arah **tanpa harus
saling follow** — ini yang menghubungkan Shop ke Chat E2EE.

---

## 5. Demo Chat E2EE

### a. Chat visual (Matrix/Element) — paling mudah

1. Buka menu **💬 Chat E2EE** di halaman demo.
2. Klik tombol besar **🔐 Masuk & Buka Chat**. Tidak ada kolom homeserver,
   tidak perlu membuat room, dan tidak perlu mengundang akun.
3. Login `test1` / `MokiTest1-A` di halaman Zitadel. Setelah itu room
   terenkripsi langsung terbuka.
4. Untuk membalas, buka halaman chat yang sama di jendela
   **Incognito/Private**, klik tombol yang sama, lalu login `test2` /
   `MokiTest2-B`.
5. Kirim pesan dari kedua jendela. Pesan tampil dua arah dan terenkripsi
   end-to-end.

Penting: login **kedua akun dulu**, baru kirim pesan. Pesan yang dikirim
sebelum akun kedua login tidak bisa dibaca akun kedua — ini perilaku normal
E2EE, bukan error.

Setiap klik **Masuk & Buka Chat** selalu membuka halaman login Zitadel lagi
(tidak auto-login akun sebelumnya). Jika tidak sengaja login dengan akun lain,
klik tombol itu lagi dan login dengan `test1` atau `test2`; sesi chat lama
dibersihkan otomatis sehingga tidak muncul error “Tidak dapat memulihkan sesi”.

Element di-host sendiri di `https://chat.mokibox.my.id/`, sehingga homeserver
sudah terpasang di konfigurasi dan tidak pernah ditanyakan ke pengguna. Room
demo dibuat otomatis oleh:

```bash
bash scripts/local/chat-room-provision.sh
```

Jika muncul toast **“Verifikasi sesi ini”** atau **“Aktifkan notifikasi”**,
klik **Nanti** / **Abaikan**; itu pengaturan opsional dan tidak menghalangi
chat.

### b. Relay DM Go (terhubung ke Shop) — bukti ciphertext

Jalankan dari folder proyek:

```bash
bash scripts/local/chat-demo.sh
```

Script ini:

1. Login test1 (penjual) & test2 (pembeli).
2. Membuat listing sementara + Contact Seller.
3. Menjalankan alur Olm asli: register device → verifikasi fingerprint →
   kirim ciphertext → penjual mendekripsi plaintext.
4. Membereskan listing sementara.

Sukses bila output berakhir dengan:

```
DMDEMO_OK
```

Server hanya menyimpan ciphertext; kunci privat tidak pernah dikirim ke server.

---

## 6. Alur demo 5 menit untuk supervisor

1. **Live (2 menit):** buat stream → **Demo Live tanpa Kamera** → tunjukkan
   status TAYANG dan video HLS → stop → putar **Replay MP4**.
2. **Shop (1,5 menit):** buat listing + foto → browse → favorite → contact
   seller dari akun kedua.
3. **Chat (1,5 menit):** buka chat di dua jendela, login `test1` dan `test2`,
   lalu kirim pesan dua arah. Setelah itu tunjukkan Contact Seller membuka DM
   dan jalankan `chat-demo.sh` sampai `DMDEMO_OK`.

---

## 7. Jika ada masalah

| Gejala | Penyebab / solusi |
|--------|-------------------|
| Halaman membuka situs production/VPS | `/etc/hosts` belum diarahkan. Jalankan `sudo bash scripts/local/hosts.sh add`, cek `getent hosts api.mokibox.my.id`. |
| Peringatan sertifikat | CA belum dipercaya. Jalankan `bash scripts/local/trust-ca.sh`, restart browser; Firefox import manual (langkah 1b). |
| Login error `redirect_uri` | Redirect URI app Zitadel tidak cocok. Jalankan `bash scripts/local/zitadel-provision.sh` (idempoten; tidak merotasi secret web). |
| Chat SSO 500 | Callback Tuwunel salah. Pastikan `docker-compose.local.yml` memakai `/_matrix/client/unstable/login/sso/callback/...`, lalu `docker compose ... up -d --force-recreate tuwunel`. |
| Chat “Room belum siap” | Jalankan `bash scripts/local/chat-room-provision.sh`, lalu refresh halaman. |
| Chat otomatis login akun lama | Sudah diatasi: tombol chat selalu memaksa login Zitadel. Klik **Masuk & Buka Chat** lagi dan login dengan akun yang benar. |
| Chat “Tidak dapat memulihkan sesi” | Sesi lama sekarang dibersihkan otomatis saat login. Ulangi klik **Masuk & Buka Chat** dan login `test1`/`test2`. |
| Chat login kembali ke halaman awal | Cek `mokibox-element` berjalan dan `https://chat.mokibox.my.id/config.json` terbuka. |
| Pesan lama tidak bisa dibaca akun kedua | Normal untuk E2EE. Login kedua akun dulu, baru kirim pesan baru. |
| Panel live chat tidak muncul / token 404 | Pastikan `LIVE_CHAT_ENABLED=true`, secret `CENTRIFUGO_*` terisi, dan stack dinyalakan dengan `--profile live-chat`; cek `docker compose ... logs centrifugo api-gateway`. |
| Live chat gagal WebSocket (403) | Origin halaman belum ada di `CENTRIFUGO_ALLOWED_ORIGINS`; nilai lokal default compose adalah `https://api.mokibox.my.id https://mokibox.my.id`. |
| Kamera tidak bisa mulai | Izinkan kamera di browser; pastikan membuka `https://` (bukan `http://`); tutup aplikasi lain yang memakai kamera. |
| `Kamera ditolak: The object can not be found here` | Laptop tidak mendeteksi kamera sama sekali (cek `ls /dev/video*`). Coba Fn+F8 (toggle kamera Lenovo), cek BIOS, lalu restart. Untuk demo tetap jalan, pakai **🎬 Demo Live tanpa Kamera**. |
| HLS 404/500 | Tunggu 2–5 detik, klik **Tonton via HLS** lagi, atau pakai **WHEP**. Pastikan publisher H264 (lihat log halaman). |
| Port 80/443 sudah dipakai | Hentikan nginx/Apache/aaPanel di host: `sudo ss -ltnp | grep -E ':80|:443'`. |
| Layanan restart terus | `docker compose ... logs --tail=100 <service>`; biasanya volume/port/secret. |

---

## 8. Mematikan / mereset demo

Matikan tanpa menghapus data:

```bash
docker compose -f docker-compose.yml -f docker-compose.local.yml --profile live-chat down
```

Hapus data aplikasi demo (database MokiBox, chat Tuwunel, foto RustFS) —
**hati-hati**:

```bash
docker compose -f docker-compose.yml -f docker-compose.local.yml --profile live-chat down -v
```

Perintah itu **tidak** menghapus akun/app Zitadel karena Zitadel berjalan di
compose project terpisah. Untuk reset total Zitadel lokal, jalankan `down -v`
dari direktori `zitadel-compose` Anda, lalu provisioning ulang. Jangan lakukan
ini pada Zitadel yang dipakai lingkungan lain.

Kembalikan `/etc/hosts`:

```bash
sudo bash scripts/local/hosts.sh remove
```

---

## 9. Quality check (untuk teknis)

```bash
bash scripts/local/qc.sh
```

Script menjalankan: `gofmt`, `go build`, `go vet`, `staticcheck`, unit test,
race test, integration test di database disposable, cek drift `sqlc`,
Redocly Swagger lint, `docker compose config -q`, dan `nginx -t`.

Catatan: integration test memakai database **mokibox_test** dan tidak menyentuh
data demo di **mokibox_demo**.
