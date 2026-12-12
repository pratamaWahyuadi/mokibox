# Panduan Integrasi Matrix untuk Aplikasi MokiBox

Ditulis untuk pemula yang belum mengenal Matrix sama sekali.  
Semua yang diperlukan untuk membuat aplikasi bisa buat akun Matrix dan nyambung ke Matrix ada di sini.

---

## 1. Apa itu Matrix?

Matrix adalah protokol chat terdesentralisasi (mirip WhatsApp/Telegram tapi open).  
Setiap pengguna punya alamat seperti:

```
@username:nama-server.com
```

Contoh: `@test1:mokibox.my.id`

Untuk bisa pakai Matrix, aplikasi butuh **Matrix Homeserver** — server yang menampung akun, room, dan pesan.

---

## 2. Apa yang Sudah Ada di MokiBox?

MokiBox sudah menyediakan hampir semua komponen Matrix. Kamu (atau temanmu yang bikin app) cuma perlu memakainya:

| Komponen | Fungsi | Sudah ada di MokiBox? |
|---|---|---|
| **Matrix Homeserver** | Tempat akun & pesan Matrix disimpan | ✅ **Tuwunel** (`mokibox-tuwunel`) |
| **Matrix Client (UI)** | Aplikasi chat yang dilihat user | ✅ **Element Web** (atau bisa bikin sendiri) |
| **Login SSO** | Login pakai akun MokiBox (Zitadel) | ✅ Sudah terintegrasi |
| **Token Matrix** | Kunci untuk nyambung ke Matrix dari app | ✅ Endpoint `/api/chat/token` |

Yang harus kamu buat sendiri hanyalah sisi **aplikasi (frontend/mobile)** yang memanggil endpoint token dan menjalankan Matrix client.

---

## 3. Arsitektur Secara Sederhana

```
[ Aplikasi Kamu ] --(login)--> [ Zitadel ] --(OIDC)--> [ Tuwunel (Matrix) ]
        |                          |                     |
        |--(POST /api/chat/token)--> [ API Gateway ] --(CHAT_JWT_SECRET)--> [ Tuwunel ]
        |                          |
        |--(Matrix client)--> [ Tuwunel :8008 ]
```

Alurnya untuk satu pengguna:
1. User login di aplikasi kamu (pakai akun MokiBox/Zitadel).
2. Aplikasi meminta token Matrix ke endpoint `/api/chat/token`.
3. API Gateway memeriksa `CHAT_JWT_SECRET`, lalu mengembalikan `access_token` Matrix.
4. Aplikasi menggunakan `access_token` itu untuk nyambung ke Matrix homeserver (`https://chat.mokibox.my.id:8008`).
5. User bisa buat room, kirim pesan, dll.

---

## 4. Persyaratan Sebelum Memulai

Pastikan hal berikut sudah tersedia di server/VPS tempat MokiBox dijalankan:

### 4.1 Docker & Docker Compose
Stack MokiBox berjalan lewat Docker. Pastikan Docker dan Docker Compose terinstal.

### 4.2 Domain & DNS
Kamu butuh domain untuk Matrix. Di MokiBox pakai subdomain:

```
chat.mokibox.my.id
```

Pastikan DNS `chat.mokibox.my.id` mengarah ke IP VPS.

### 4.3 TLS / SSL
Matrix membutuhkan HTTPS/WSS. Di lingkungan lokal pakai `mkcert` (sudah ada di `deploy/local/certs/`). Di produksi pakai SSL asli (aaPanel atau certbot).

### 4.4 Port yang Dibuka
| Port | Keperluan |
|---|---|
| `8008` | Matrix client-server API (Tuwunel) |
| `8448` | Matrix federation (server ke server) |
| `443`  | HTTPS/WSS untuk browser (lewat nginx) |

---

## 5. Variabel Lingkungan (`.env`)

Tambahkan baris berikut ke file `.env` di direktori utama MokiBox:

```dotenv
# ============================
# MATRIX / TUWUNEL
# ============================

# Kunci rahasia yang DIPAKAI SAMA di aplikasi dan Tuwunel.
# Harus sama persis, min 32 karakter. JANGAN sampai bocor.
CHAT_JWT_SECRET=ganti-dengan-random-string-min-32-karakter

# URL publik Tuwunel (digunakan oleh aplikasi untuk callback OIDC)
TUWUNEL_PUBLIC_URL=https://chat.mokibox.my.id

# Server name Matrix (biasanya sama dengan domain)
MATRIX_SERVER_NAME=mokibox.my.id

# ============================
# ZITADEL (OIDC / SSO)
# ============================

ZITADEL_ISSUER_URL=https://auth.mokibox.my.id
ZITADEL_CHAT_CLIENT_ID=<client-id-dari-zitadel>
ZITADEL_CHAT_CLIENT_SECRET=<client-secret-dari-zitadel>
```

### Cara generate `CHAT_JWT_SECRET`:
```bash
openssl rand -hex 32
```

Simpan hasilnya. Nilainya harus **sama** di:
- `.env` MokiBox (dibaca oleh API Gateway dan Tuwunel)
- Aplikasi kamu (untuk memverifikasi token, jika perlu)

---

## 6. Endpoint yang Harus Dipakai Aplikasi

Semua endpoint di bawah ini di-host oleh **API Gateway** MokiBox (`https://api.mokibox.my.id`).

### 6.1 Ambil Token Matrix (PENTING)

**Request:**
```
POST /api/chat/token
Authorization: Bearer <ZITADEL_ACCESS_TOKEN>
Content-Type: application/json
```

**Response (contoh):**
```json
{
  "data": {
    "token": "eyJhbGciOiJIUzI1NiIs...",  // JWT untuk login ke Matrix
    "expires_at": "2026-12-13T10:00:00Z",
    "user_id": "401542322820481027"      // localpart (lowercase Zitadel ID)
  }
}
```

Catatan:
- Endpoint ini butuh `Authorization: Bearer <token>` dari Zitadel (user sudah login).
- Method harus **POST** (bukan GET).
- `token` adalah **JWT** yang harus ditukar ke Matrix access token via endpoint Matrix login (`/_matrix/client/v3/login` dengan `login_type=m.login.jwt`).
- `user_id` adalah localpart Matrix (lowercase Zitadel ID). Alamat Matrix lengkap: `@<user_id>:chat.mokibox.my.id`.
- `home_server` adalah `https://chat.mokibox.my.id` (tetap, tidak dikembalikan di response).

### 6.2 Informasi Stream (opsional, untuk chat live)

Jika aplikasi kamu juga mau bikin chat terkait siaran live:

```
GET /api/live/streams/{id}/chat/token
Authorization: Bearer <ZITADEL_ACCESS_TOKEN>
```

Kembalikan token Centrifugo untuk chat realtime siaran live (berbeda dengan Matrix).

---

## 7. Cara Kerja Login & Matrix (Alur Lengkap)

### Langkah 1: User login ke Zitadel
Aplikasi kamu arahkan user ke halaman login Zitadel. Setelah berhasil, aplikasi dapat **Zitadel access token**.

### Langkah 2: Aplikasi minta JWT Matrix
```bash
curl -sk -X POST https://api.mokibox.my.id/api/chat/token \
  -H "Authorization: Bearer <ZITADEL_ACCESS_TOKEN>" \
  -H "Content-Type: application/json"
```

### Langkah 3: Tukar JWT ke Matrix Access Token
JWT dari langkah 2 harus ditukar ke access token Matrix lewat endpoint login Matrix:

```bash
curl -sk -X POST https://chat.mokibox.my.id/_matrix/client/v3/login \
  -H "Content-Type: application/json" \
  -d '{"type":"m.login.jwt","token":"<JWT_DARI_LANGKAH_2>"}'
```

Response berisi `access_token`, `device_id`, `user_id` (Matrix ID lengkap).

### Langkah 4: Aplikasi connect ke Matrix
Pakai Matrix client (misal `matrix-js-sdk` di JavaScript, atau `matrix-rust-sdk` di mobile):

```javascript
import { MatrixClient } from "matrix-js-sdk";

const client = MatrixClient.create({
  baseUrl: "https://chat.mokibox.my.id",
  accessToken: "<MATRIX_ACCESS_TOKEN_DARI_LANGKAH_3>",
  userId: "@401542322820481027:chat.mokibox.my.id",  // dari response langkah 3
  deviceId: "<DEVICE_ID_DARI_LANGKAH_3>",             // dari response langkah 3
});

await client.startClient();
client.on("Room.timeline", (event) => {
  console.log("Pesan baru:", event.getContent().body);
});
```

### Langkah 4: Buat atau gabung room
```javascript
const room = await client.createRoom({
  name: "Obrolan Keluarga",
  is_direct: false,
});

console.log("Room ID:", room.roomId); // contoh: !abc123:mokibox.my.id
```

Kirim pesan:
```javascript
await client.sendTextMessage(room.roomId, "Halo dari aplikasi MokiBox!");
```

---

## 8. Konfigurasi Tuwunel (Sudah Ada di Repo)

File `deploy/tuwunel/tuwunel.toml` sudah dikonfigurasi untuk MokiBox. Poin pentingnya:

```toml
[TUWUNEL]
server_name = "mokibox.my.id"
jwt_key = "${CHAT_JWT_SECRET}"

[TUWUNEL.IDENTITY_PROVIDER.0]
issuer_url = "${ZITADEL_ISSUER_URL}"
client_id = "${ZITADEL_CHAT_CLIENT_ID}"
client_secret = "${ZITADEL_CHAT_CLIENT_SECRET}"
userid_claims = ["sub"]      # Penting: satu Zitadel sub = satu akun Matrix
trusted = true
```

**`userid_claims = ["sub"]`** berarti Matrix localpart diambil dari klaim `sub` Zitadel.  
Jika satu user punya dua `sub` yang berbeda, mereka akan dapat **dua akun Matrix berbeda**. Pastikan di aplikasi kamu login konsisten.

---

## 9. File Kunci di Repo MokiBox

| File | Fungsi |
|---|---|
| `deploy/tuwunel/tuwunel.toml` | Konfigurasi Tuwunel (Matrix homeserver) |
| `deploy/element/config.json` | Konfigurasi Element Web (UI chat) |
| `api-gateway/routes.go` | Route `POST /api/chat/token` dan `/api/live/*/chat/*` |
| `api-gateway/handlers/` | Logika verifikasi token & chat |
| `docker-compose.yml` | Menyambungkan semua service (Tuwunel, Element, API Gateway) |
| `.env.example` | Contoh variabel yang harus diisi |

---

## 10. Checklist Implementasi (Tandai Selesai)

- [ ] Domain `chat.mokibox.my.id` sudah arahkan ke IP VPS
- [ ] TLS/SSL aktif untuk `chat.mokibox.my.id`
- [ ] Port `443` (HTTPS) dibuka di firewall; Matrix client connect lewat nginx proxy ke `chat.mokibox.my.id` (port 8008 internal, tidak perlu dibuka langsung)
- [ ] `CHAT_JWT_SECRET` dibuat (`openssl rand -hex 32`)
- [ ] `CHAT_JWT_SECRET` ditambahkan ke `.env` di VPS
- [ ] OIDC app dibuat di Zitadel (dapat `client_id` dan `client_secret`)
- [ ] `ZITADEL_CHAT_CLIENT_ID` dan `ZITADEL_CHAT_CLIENT_SECRET` diisi di `.env`
- [ ] `TUWUNEL_PUBLIC_URL` diisi di `.env`
- [ ] Docker Compose dijalankan: `docker compose -f docker-compose.yml -f docker-compose.local.yml up -d`
- [ ] Aplikasi bisa panggil `POST /api/chat/token` dan dapat JWT untuk login Matrix
- [ ] Aplikasi bisa connect ke Matrix pakai `matrix-js-sdk` atau SDK lain
- [ ] Test buat room dan kirim pesan berhasil

---

## 11. Contoh `.env` Lengkap (Bagian Matrix)

```dotenv
# --- Matrix / Tuwunel ---
CHAT_JWT_SECRET=a1b2c3d4e5f6...isi-dengan-openssl-rand-hex-32
TUWUNEL_PUBLIC_URL=https://chat.mokibox.my.id
MATRIX_SERVER_NAME=mokibox.my.id

# --- Zitadel OIDC ---
ZITADEL_ISSUER_URL=https://auth.mokibox.my.id
ZITADEL_CHAT_CLIENT_ID=xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx
ZITADEL_CHAT_CLIENT_SECRET=xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx
```

---

## 12. Troubleshooting (Pemula)

| Gejala | Kemungkinan Penyebaik | Solusi |
|---|---|---|
| `401 Unauthorized` saat `/api/chat/token` | Zitadel token salah/kadaluarsa | Login ulang, ambil Zitadel access token baru |
| Matrix client tidak bisa connect | TLS/SSL belum aktif atau nginx proxy tidak jalan | Aktifkan HTTPS, pastikan nginx proxy ke `chat.mokibox.my.id` jalan |
| User dapat 2 akun Matrix | `sub` Zitadel berbeda di tiap login | Pastikan login pakai akun Zitadel yang sama |
| `.well-known` tidak ketemu | Nginx belum serve `/.well-known/matrix/client` | Cek `deploy/nginx/default.conf` atau `local-tls.conf` |
| `CHAT_JWT_SECRET` tidak cocok | Nilai berbeda di `.env` dan aplikasi | Sama-kan nilai `CHAT_JWT_SECRET` di kedua sisi |

---

## 13. Referensi Penting

- Dokumentasi Tuwunel: `ghcr.io/matrix-construct/tuwunel:v1.8.1`
- Matrix JS SDK: `https://github.com/matrix-org/matrix-js-sdk`
- Spesifikasi Matrix: `https://spec.matrix.org/`
- Zitadel OIDC: `https://zitadel.com/docs`

---

## 14. Kontak & Catatan

Jika ada kendala teknis terkait kode MokiBox (API Gateway, Tuwunel, Zitadel), tanya kepada tim pengembang MokiBox. Jika kendala terkait implementasi aplikasi kamu sendiri (frontend/mobile), bisa rujuk dokumentasi Matrix JS SDK atau tanya komunitas Matrix.

**Catatan:** Fitur Matrix di MokiBox tetap menggunakan autentikasi melalui Zitadel. Jangan membuat sistem login terpisah untuk Matrix — gunakan akun MokiBox yang sudah ada.
