# API Contract — TikTok Clone Backend MVP

## 0. Asumsi Teknis & Konvensi

### Asumsi teknis

1. **Notifikasi lifecycle user dari Zitadel** memakai **Actions V2 Target**, bukan webhook generik (fitur itu tidak ada di Zitadel). Payload dikirim oleh Zitadel sesuai format event Actions V2:
   ```json
   {
     "aggregateID": "336494809936035843",
     "aggregateType": "user",
     "resourceOwner": "336392597046099971",
     "instanceID": "336392597046034435",
     "version": "v2",
     "sequence": 1,
     "event_type": "user.removed",
     "created_at": "2025-01-01T12:20:00Z",
     "userID": "336392597046755331",
     "event_payload": { }
   }
   ```
   User ID terdampak diambil dari field `aggregateID` (user yang terdampak
  event; `userID` hanya fallback bila `aggregateID` kosong — `userID`
  biasanya adalah AKTOR/admin).
  `event_type` yang relevan: `user.removed` (user dihapus) dan `user.deactivated` (user dinonaktifkan) — nilai ini konstanta resmi Zitadel, bukan skema custom.

   Signature diletakkan di header `ZITADEL-Signature`, formatnya `t=<timestamp>,v1=<hmac_hex>`. HMAC dihitung dari `timestamp + "." + raw_body` menggunakan `signingKey` yang didapat sekali dari response `CreateTarget` (disimpan sebagai `ZITADEL_TARGET_SIGNING_KEY`), **bukan** secret statis yang dibuat sendiri. Verifikasi memakai helper resmi `actions.ValidateRequestPayload` dari `github.com/zitadel/zitadel-go/v3/pkg/actions`.

2. **`DELETE /api/users/me`** ditambahkan untuk memenuhi US-09 / FR-USER-03, karena PRD tidak mencantumkan endpoint eksplisit untuk user menghapus akunnya. Endpoint ini hanya menghapus data lokal; penghapusan akun di Zitadel tetap dilakukan via UI Zitadel atau webhook.

3. **HLS private** membutuhkan endpoint tambahan `GET /api/videos/:id/playlist.m3u8`. `hls_playlist_url` pada video detail akan menunjuk ke endpoint ini, bukan URL statis R2. Endpoint ini me-rewrite playlist agar berisi presigned URL untuk tiap segmen `.ts`.

4. **Avatar privat di R2:** `avatar_url` response adalah presigned GET URL untuk `avatar_key`; avatar tetap dapat dilihat siapa pun yang memiliki URL, termasuk dari akun privat.

5. **Username** kini **bisa diubah oleh pemiliknya** melalui endpoint baru `PUT /api/users/me/username` (maksimal sekali per 7 hari, lihat bagian "Username change"). `PUT /api/users/me` TETAP tidak menerima `username` — field itu immutable lewat endpoint profil (kompatibilitas lama dipertahankan). `PUT /api/users/me` mengubah `display_name`, `bio`, `avatar_url` eksternal (kompatibilitas), dan `is_private`; bila `avatar_url` diberikan, avatar R2 aktif dan intent upload tertunda dibersihkan.

6. **Visibility**:
   - User non-aktif (`is_active = false`) tidak bisa diakses publik.
   - Akun private: video hanya bisa dilihat oleh follower.
   - Video non-`READY` hanya bisa dilihat oleh pemiliknya.
   - Endpoint read pada resource yang tidak berhak akses mengembalikan `404`, bukan `403`, untuk mencegah resource enumeration.

### Konvensi

- **Base URL**: `https://api.example.com`
- **Semua endpoint** di bawah `/api/*` kecuali webhook membutuhkan header:
  ```
  Authorization: Bearer <access_token_zitadel>
  ```
- **Format JSON**: `snake_case`, mengikuti nama kolom database.
- **Timestamp**: RFC3339 UTC, contoh: `2025-01-01T10:00:00Z`.
- **Content-Type**: `application/json; charset=utf-8`.
- **Pagination**: semua list endpoint memakai query param:
  - `limit`: default `20`, maksimal `50`
  - `cursor`: string opaque dari response sebelumnya
  - Response pagination:
    ```json
    {
      "data": [],
      "pagination": {
        "next_cursor": null
      }
    }
    ```

### Format response sukses

- Resource tunggal:
  ```json
  {
    "data": { }
  }
  ```

- List resource:
  ```json
  {
    "data": [],
    "pagination": {
      "next_cursor": null
    }
  }
  ```

- DELETE tanpa body: `204 No Content`.

### Format error standar

Semua error menggunakan format:

```json
{
  "error": {
    "code": "ERROR_CODE",
    "message": "Deskripsi error untuk manusia",
    "details": [
      {
        "field": "content",
        "message": "Field error spesifik"
      }
    ]
  }
}
```

`details` hanya wajib untuk `400 VALIDATION_ERROR`.

Contoh per status:

```json
{
  "error": {
    "code": "VALIDATION_ERROR",
    "message": "Validation failed",
    "details": [
      {
        "field": "content",
        "message": "must be between 1 and 1000 characters"
      }
    ]
  }
}
```

```json
{
  "error": {
    "code": "UNAUTHORIZED",
    "message": "Missing or invalid access token"
  }
}
```

```json
{
  "error": {
    "code": "FORBIDDEN",
    "message": "You are not allowed to perform this action"
  }
}
```

```json
{
  "error": {
    "code": "NOT_FOUND",
    "message": "Resource not found"
  }
}
```

```json
{
  "error": {
    "code": "VIDEO_STATUS_CONFLICT",
    "message": "Video is not in a confirmable state"
  }
}
```

```json
{
  "error": {
    "code": "USERNAME_TAKEN",
    "message": "Username already taken",
    "status": 409
  }
}
```

```json
{
  "error": {
    "code": "USERNAME_CHANGE_COOLDOWN",
    "message": "Username can only be changed once every 7 days",
    "details": [
      {
        "field": "next_change_at",
        "message": "2026-12-02T07:53:09Z"
      }
    ]
  }
}
```

Respons `USERNAME_CHANGE_COOLDOWN` (429) juga memuat header **`Retry-After`** (detik, dihitung dari waktu database).

Kode khusus download (issue #121):

- `DOWNLOAD_DISABLED` → `403`. Video terlihat, tetapi owner mematikan download dan requester bukan owner.
- `DOWNLOAD_NOT_READY` → `409`. Video terlihat, tetapi artefak MP4 belum ada (masih diproses, remux gagal, atau objek hilang).

Kegagalan visibilitas pada endpoint download tetap `404 NOT_FOUND` yang identik dengan video yang tidak ada, bukan `403`.

### Username change — `PUT /api/users/me/username`

Endpoint bagi user terautentikasi untuk mengubah username miliknya sendiri:

- **Aturan validasi** (400 `VALIDATION_ERROR`): 3–30 karakter; hanya `a-z`, `0-9`, `.`, `_`; tidak diawali/diakhiri titik; tanpa titik berurutan; bukan reserved word (`admin, support, mokibox, api, me, system, root, official, help, security`); awalan `deleted_` dilarang (namespace tombstone). Input dinormalisasi ke lowercase sebelum divalidasi/disimpan.
- **Ganti ke username sendiri yang sama** → 400 `VALIDATION_ERROR` tanpa mengonsumsi cooldown.
- **Cooldown 7 hari** ditegakkan oleh SATU statement `UPDATE` bersyarat yang memakai `now()` database (atomik, tahan race). Cooldown hanya terkonsumsi saat perubahan berhasil. `username_changed_at` NULL = belum pernah ganti → perubahan pertama langsung boleh.
- **Keunikan case-insensitive** via unique index `uq_users_username_lower (lower(username))`; pelanggaran → 409 `USERNAME_TAKEN`.
- **Username lama langsung bebas diambil orang lain** (tanpa tabel riwayat) — risiko impersonasi diterima (keputusan produk; opsi tabel riwayat = follow-up).
- **Snapshot username pada payload notifikasi lama TIDAK di-rewrite** — notifikasi historis tetap menampilkan username saat kejadian (konsisten dengan pola snapshot existing).
- **Visibility field (K11):** `username_changed_at` HANYA muncul di `GET /api/users/me`, `PUT /api/users/me`, dan `PUT /api/users/me/username` (schema `SelfUserProfile`). Profil publik `GET /api/users/{id}` (`UserProfile`) TIDAK memuat field ini.
- Migrasi `016_username_change.sql` wajib diterapkan SEBELUM gateway baru naik.

```json
{
  "error": {
    "code": "INTERNAL_ERROR",
    "message": "Internal server error"
  }
}
```

---

## 1. Daftar Endpoint

| Method | Path | Deskripsi | Auth |
|---|---|---|---|
| GET | `/api/users/me` | Profil sendiri | JWT |
| PUT | `/api/users/me` | Update profil sendiri | JWT |
| POST | `/api/users/me/avatar/upload-intent` | Minta presigned URL foto profil | JWT |
| POST | `/api/users/me/avatar/confirm` | Validasi dan aktifkan foto profil | JWT |
| DELETE | `/api/users/me` | Hapus akun sendiri + data lokal | JWT |
| GET | `/api/users/:id` | Profil user lain | JWT |
| GET | `/api/users/:id/videos` | List video milik user | JWT |
| POST | `/api/users/:id/follow` | Follow user | JWT |
| DELETE | `/api/users/:id/follow` | Unfollow user | JWT |
| GET | `/api/users/:id/followers` | List followers | JWT |
| GET | `/api/users/:id/following` | List following | JWT |
| GET | `/api/feed/home` | Home feed | JWT opsional (anonim = timeline publik) |
| GET | `/api/search` | Search users + videos | JWT opsional (anonim = hasil publik) |
| GET | `/api/hashtags/search` | Autocomplete nama hashtag (prefix) | JWT opsional + `HASHTAGS_ENABLED` |
| GET | `/api/hashtags/trending` | Hashtag trending 24 jam | JWT opsional + `HASHTAGS_ENABLED` |
| GET | `/api/hashtags/:name` | Metadata + jumlah video satu hashtag | JWT opsional + `HASHTAGS_ENABLED` |
| GET | `/api/hashtags/:name/videos` | List video satu hashtag (cursor) | JWT opsional + `HASHTAGS_ENABLED` |
| POST | `/api/videos/upload-intent` | Minta presigned URL upload | JWT |
| POST | `/api/videos/confirm` | Konfirmasi upload selesai | JWT |
| GET | `/api/videos/:id` | Detail video + signed media URL | JWT opsional (anonim = video publik) |
| GET | `/api/videos/:id/status` | Status processing video | JWT (owner) |
| GET | `/api/videos/:id/playlist.m3u8` | HLS playlist dengan presigned segment URL | JWT / signed token |
| GET | `/api/videos/:id/download` | URL download MP4 (presigned, short-lived) | JWT |
| PATCH | `/api/videos/:id/download-permission` | Switch download per-video | JWT (owner) |
| DELETE | `/api/videos/:id` | Hapus video | JWT (owner) |
| POST | `/api/videos/:id/like` | Like video | JWT |
| DELETE | `/api/videos/:id/like` | Unlike video | JWT |
| POST | `/api/videos/:id/comments` | Buat comment | JWT |
| GET | `/api/videos/:id/comments` | List comment | JWT |
| DELETE | `/api/comments/:id` | Hapus comment | JWT (owner) |
| POST | `/api/comments/:id/reply` | Reply comment | JWT |
| POST | `/api/videos/:id/view` | Track view | JWT |
| GET | `/api/notifications` | List notifikasi | JWT |
| PUT | `/api/notifications/read-all` | Tandai semua notifikasi dibaca | JWT |
| POST | `/api/live/streams` | Buat stream + publish token | JWT + `LIVE_ENABLED` |
| GET | `/api/live/streams` | List stream + liveness MediaMTX | Publik + `LIVE_ENABLED` |
| GET | `/api/live/streams/:id` | Detail stream + playback URL | Publik + `LIVE_ENABLED` |
| POST | `/api/live/streams/:id/stop` | End + disconnect publisher; idempoten | JWT owner + `LIVE_ENABLED` |
| POST | `/api/live/mediamtx/auth` | Callback internal MediaMTX | URL secret; diblok di nginx |
| POST | `/api/dm/device` | Register/re-register DM device | JWT + feature flag |
| POST | `/api/dm/device/one-time-keys` | Upload signed Olm one-time keys | JWT + feature flag |
| GET | `/api/dm/users/:id/key-bundle` | Claim peer key bundle | JWT + feature flag |
| POST | `/api/dm/messages` | Kirim Olm ciphertext | JWT + feature flag |
| GET | `/api/dm/inbox` | Poll inbox ciphertext | JWT + feature flag |
| POST | `/api/dm/inbox/:message_id/ack` | Acknowledge dan hapus ciphertext | JWT + feature flag |
| POST | `/api/webhooks/zitadel` | Actions V2 target — notifikasi lifecycle user | HMAC signature (`ZITADEL-Signature`) |

Response live memakai envelope standar. Create mengembalikan `stream`,
`rtmp_url`, `publish_token`, dan `token_expires_at`; token di-append sebagai
`?token=<publish_token>` pada RTMP URL. List mengembalikan `data.streams`.
Kegagalan kick setelah row ended menghasilkan `503 LIVE_STOP_INCOMPLETE` dan
aman untuk retry. Schema rinci tersedia di `/api/docs/swagger.json`.
Marketplace memakai kontrak terpisah di `planning/15_marketplace_v1.md`; chat
utama berjalan melalui Matrix/Tuwunel, bukan REST gateway.

---

## 2. Object Umum

### UserSummary

Dipakai di dalam video/comment/feed.

```json
{
  "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
  "username": "alice",
  "display_name": "Alice Wonder",
  "avatar_url": "https://r2.example.com/avatars/alice.jpg",
  "is_private": false
}
```

### UserProfile

Dipakai di endpoint profil.

```json
{
  "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
  "username": "alice",
  "display_name": "Alice Wonder",
  "bio": "Cat lover",
  "avatar_url": "https://r2.example.com/avatars/alice.jpg",
  "is_private": false,
  "is_active": true,
  "created_at": "2025-01-01T10:00:00Z"
}
```

Untuk `GET /api/users/:id`, ditambahkan:

```json
{
  "is_following": true,
  "follower_count": 10,
  "following_count": 7
}
```

### VideoObject

```json
{
  "id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
  "user_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
  "title": "My first video",
  "description": "Cute cat video",
  "hashtags": ["cat", "cute"],
  "duration_seconds": 45,
  "status": "READY",
  "likes_count": 12,
  "views_count": 340,
  "comments_count": 5,
  "created_at": "2025-01-01T12:00:00Z",
  "thumbnail_url": "https://r2.example.com/thumb/...?...",
  "hls_playlist_url": "https://api.example.com/api/videos/d3f4.../playlist.m3u8?token=...",
  "share_url": "https://api.example.com/v/d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
  "can_download": true,
  "allow_download": null,
  "liked_by_me": false,
  "is_owner": false,
  "user": {
    "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
    "username": "alice",
    "display_name": "Alice Wonder",
    "avatar_url": "https://r2.example.com/avatars/alice.jpg",
    "is_private": false
  }
}
```

Untuk video non-`READY`, `thumbnail_url`, `hls_playlist_url`, dan `share_url` bernilai `null`, dan `duration_seconds` bisa `null`. Field `hashtags` selalu berupa array (bisa kosong), tidak pernah `null`; isinya di-parse dari `description` saat `POST /api/videos/confirm`.

`can_download` (issue #121) bernilai `true` hanya jika viewer terautentikasi, video `READY`, artefak MP4 sudah ada, dan viewer adalah owner atau `allow_download=true`. Anonymous selalu `false`. Field ini selalu ada di `VideoObject` dan `UserVideoItem`.

`allow_download` adalah konfigurasi owner dan **hanya muncul untuk pemilik** (`is_owner=true`); anonymous dan non-owner tidak menerima field ini. Nilainya diwarisi dari `users.default_allow_download` saat upload-intent dan bisa diubah per-video lewat `PATCH /api/videos/:id/download-permission`. Default produk: `true` (opt-out).

`share_url` adalah URL kanonik `PUBLIC_WEB_URL/v/<id>` (default `API_BASE_URL`). Tidak pernah diturunkan dari header `Host`/`X-Forwarded-Host`. Hanya terisi untuk video `READY` milik akun non-privat; video akun privat dan video yang belum selesai tidak bisa dibagikan secara anonim sehingga nilainya `null`.

`retry_count` adalah field internal dan **hanya muncul untuk pemilik video**. Respons anonymous dan non-owner tidak memuat field ini (sama seperti `r2_key` yang tidak pernah dikirim).

### CommentObject

```json
{
  "id": "c0ffe-1234-....",
  "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
  "user_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
  "parent_id": null,
  "content": "Nice video!",
  "created_at": "2025-01-01T12:05:00Z",
  "user": {
    "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
    "username": "alice",
    "display_name": "Alice Wonder",
    "avatar_url": "https://r2.example.com/avatars/alice.jpg",
    "is_private": false
  }
}
```

### NotificationObject

```json
{
  "id": "n-1234-....",
  "user_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
  "actor_id": "9f7d3c86-....",
  "type": "like",
  "payload": {
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "username": "bob"
  },
  "is_read": false,
  "created_at": "2025-01-01T12:06:00Z"
}
```

---

## 3. Auth & User

### `GET /api/users/me`

Mengembalikan profil user yang sedang login.

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": {
    "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
    "username": "alice",
    "display_name": "Alice Wonder",
    "bio": "Cat lover",
    "avatar_url": "https://r2.example.com/avatars/alice.jpg",
    "is_private": false,
    "default_allow_download": true,
    "is_active": true,
    "created_at": "2025-01-01T10:00:00Z"
  }
}
```

`default_allow_download` hanya muncul di profil sendiri (`SelfUserProfile`); dipakai untuk video **baru** dan tidak mengubah video lama.

Error: `401`, `500`.

---

### `PUT /api/users/me`

Mengupdate profil sendiri.

Headers:

```
Authorization: Bearer <access_token>
Content-Type: application/json
```

Request body:

```json
{
  "display_name": "Alice W",
  "bio": "New bio",
  "avatar_url": "https://r2.example.com/avatars/alice-new.jpg",
  "is_private": true,
  "default_allow_download": false
}
```

Semua field opsional. `username` tidak bisa diubah. `default_allow_download` hanya memengaruhi upload berikutnya; video yang sudah ada tetap memakai nilai `allow_download` masing-masing (ubah lewat endpoint owner per-video).
`avatar_url` hanya untuk URL eksternal lama. Untuk foto yang diunggah ke MokiBox gunakan endpoint upload-intent/confirm. Jika URL eksternal yang berbeda diberikan, referensi avatar R2 aktif dan upload tertunda dibersihkan. Jika `avatar_url` berisi presigned URL avatar R2 milik user yang sama (misalnya klien mengirim balik nilai dari GET), backend memperlakukannya sebagai nilai tidak berubah dan mempertahankan avatar. Klien sebaiknya tidak mengirim `avatar_url` kecuali memang mengubah URL eksternal legacy.

Response `200 OK`:

```json
{
  "data": {
    "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
    "username": "alice",
    "display_name": "Alice W",
    "bio": "New bio",
    "avatar_url": "https://r2.example.com/avatars/alice-new.jpg",
    "is_private": true,
    "default_allow_download": false,
    "is_active": true,
    "created_at": "2025-01-01T10:00:00Z"
  }
}
```

Error: `400 VALIDATION_ERROR`, `401`, `500`.

---

### `POST /api/users/me/avatar/upload-intent`

Minta presigned PUT URL untuk mengunggah foto profil langsung ke R2 privat.

Headers: `Authorization: Bearer <access_token>`, `Content-Type: application/json`.

Request body:

```json
{
  "content_type": "image/png"
}
```

`content_type` hanya boleh `image/jpeg`, `image/png`, atau `image/webp`.

Response `201 Created`:

```json
{
  "data": {
    "avatar_key": "avatars/<userID>/<uploadUUID>.png",
    "http_method": "PUT",
    "upload_url": "https://r2.example.com/...",
    "upload_headers": {
      "Content-Type": "image/png"
    },
    "max_size_bytes": 5242880,
    "expires_at": "2025-01-01T10:15:00Z"
  }
}
```

Client wajib mengirim PUT dengan header `Content-Type` yang sama. URL berlaku sesuai `PRESIGN_UPLOAD_EXPIRY` (default 15 menit). Batas 5 MiB diverifikasi saat confirm; presigned PUT tidak membatasi ukuran di sisi R2. R2 bucket CORS harus mengizinkan metode `PUT`, header `Content-Type`, dan origin frontend.

Error: `400 VALIDATION_ERROR`, `401`, `404`, `500`.

---

### `POST /api/users/me/avatar/confirm`

Memvalidasi dan mengaktifkan foto yang sudah di-upload.

Request body:

```json
{
  "avatar_key": "avatars/<userID>/<uploadUUID>.png"
}
```

Backend memastikan key cocok dengan intent user yang masih berlaku, object ada di R2, ukuran aktual > 0 dan ≤ 5 MiB, serta format hasil decode cocok dengan JPEG/PNG/WebP yang diminta. Key aktif disimpan pada `users.avatar_key`; response memberi URL GET bertanda tangan:

```json
{
  "data": {
    "avatar_url": "https://r2.example.com/<presigned-get>"
  }
}
```

Avatar bersifat publik, termasuk pada akun privat. URL presigned dapat diakses siapa pun yang memilikinya hingga kedaluwarsa. Foto lama dan upload yang ditolak dijadwalkan untuk cleanup.

Error: `400 VALIDATION_ERROR`, `400 UPLOAD_SIZE_INVALID`, `401`, `409 UPLOAD_MISSING`, `409 AVATAR_UPLOAD_CONFLICT`, `500`.

---

### `DELETE /api/users/me`

Menghapus akun lokal beserta seluruh data user: profil, video, like, comment, follow, notifikasi, dan file R2. File R2 dihapus async maksimal 1×24 jam.

Headers:

```
Authorization: Bearer <access_token>
```

Response `204 No Content`.

Error: `401`, `500`.

---

### `GET /api/users/:id`

Mengambil profil user lain.

Path Parameter:

| Nama | Tipe |
|---|---|
| `id` | UUID |

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": {
    "id": "9f7d3c86-....",
    "username": "bob",
    "display_name": "Bob",
    "bio": "Hello!",
    "avatar_url": "https://r2.example.com/avatars/bob.jpg",
    "is_private": true,
    "is_active": true,
    "created_at": "2025-01-01T10:00:00Z",
    "is_following": true,
    "follower_count": 42,
    "following_count": 8
  }
}
```

Error: `401`, `404`, `500`.

---

### `GET /api/users/:id/videos`

List video milik user.

Query Parameters:

| Nama | Tipe | Keterangan |
|---|---|---|
| `limit` | integer | Default 20, max 50 |
| `cursor` | string | Opsional |

Rules:
- `:id` = user sendiri → semua status kecuali `DELETED`.
- `:id` = user lain → hanya video `READY`.
- Jika akun target private dan requester bukan follower → `404`.
- Jika user target non-aktif → `404`.

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": [
    {
      "id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
      "user_id": "9f7d3c86-....",
      "title": "Bob's video",
      "description": "Travel vlog",
      "duration_seconds": 60,
      "status": "READY",
      "retry_count": 0,
      "likes_count": 5,
      "views_count": 120,
      "comments_count": 2,
      "created_at": "2025-01-01T12:00:00Z",
      "thumbnail_url": null,
      "hls_playlist_url": null,
      "liked_by_me": null,
      "is_owner": false
    }
  ],
  "pagination": {
    "next_cursor": null
  }
}
```

Catatan: pada list ini `thumbnail_url`, `hls_playlist_url`, dan `liked_by_me` selalu `null` (pointer tidak pernah diisi di handler), dan TIDAK ada objek `user` embedded (beda dengan detail video / feed).

Error: `400`, `401`, `404`, `500`.

---

## 4. Upload & Transcode

### `POST /api/videos/upload-intent`

Membuat atau me-reuse record video `PENDING_UPLOAD`, lalu mengembalikan presigned URL untuk upload ke R2.

Headers:

```
Authorization: Bearer <access_token>
Content-Type: application/json
```

Request body:

```json
{
  "title": "My cat video",
  "description": "Cute cat"
}
```

`title` WAJIB (1–200 karakter setelah trim; whitespace-only ditolak dengan `400 VALIDATION_ERROR`), `description` opsional (maks 5000).

Video baru mewarisi `users.default_allow_download` sebagai `videos.allow_download` (issue #121). Nilai itu tidak muncul di body request upload-intent.

Response `201 Created` jika record `PENDING_UPLOAD` baru dibuat.  
Response `200 OK` jika user sudah punya record `PENDING_UPLOAD` dan presigned URL baru diterbitkan.

```json
{
  "data": {
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "r2_key": "uploads/3f7d3c86-a1b2-4e5f-9c0d-1234567890ab/d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456/source.mp4",
    "http_method": "PUT",
    "upload_url": "https://r2.example.com/uploads/.../source.mp4?X-Amz-...",
    "upload_headers": {
      "Content-Type": "application/octet-stream"
    },
    "min_size_bytes": 1024,
    "max_size_bytes": 209715200,
    "expires_at": "2025-01-01T12:15:00Z"
  }
}
```

Catatan upload:
- Upload dilakukan dengan `PUT` ke `upload_url`.
- Wajib mengirim header `Content-Type: application/octet-stream`.
- Body adalah file mentah video.
- Jika presigned URL expired, panggil ulang `upload-intent`. Record `PENDING_UPLOAD` yang sama akan di-reuse.

Error: `400`, `401`, `500`.

---

### `POST /api/videos/confirm`

Konfirmasi bahwa file sudah diupload ke R2. Memicu enqueue job transcode.

Headers:

```
Authorization: Bearer <access_token>
Content-Type: application/json
```

Request body:

```json
{
  "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
  "r2_key": "uploads/3f7d3c86-a1b2-4e5f-9c0d-1234567890ab/d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456/source.mp4"
}
```

Response `200 OK`:

```json
{
  "data": {
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "status": "PROCESSING",
    "retry_count": 0
  }
}
```

Error:
- `400 VALIDATION_ERROR` — body tidak valid / `r2_key` tidak cocok.
- `401`
- `404` — video tidak ditemukan.
- `409 VIDEO_STATUS_CONFLICT` — status bukan `PENDING_UPLOAD`.
- `409 UPLOAD_MISSING` — objek tidak ditemukan di R2.
- `400 UPLOAD_SIZE_INVALID` — ukuran aktual objek di luar 1 KB – 200 MB.
- `500`

---

### `GET /api/videos/:id`

Mengambil detail video. **Auth opsional** (issue #120).

Rules:
- Owner (Bearer token): bisa akses semua status.
- Non-owner login: hanya bisa akses video `READY`, dan hanya jika akun pemilik publik atau requester sudah follow. Akun privat non-follower → `404`.
- Anonymous (tanpa header): hanya video `READY` milik akun aktif dan **non-privat**. `liked_by_me=false`, `is_owner=false`, dan `retry_count` tidak dikirim.
- Semua kegagalan akses (tidak ada, non-`READY`, akun nonaktif, akun privat) → `404` yang identik.
- Token yang dikirim tetapi invalid → `401` (fail-closed), bukan diperlakukan anonymous.

Headers (opsional):

```
Authorization: Bearer <access_token>
```

Cache:
- Anonymous `200`: `Cache-Control: public, max-age=60` + `Vary: Authorization`.
- Login `200`: `Cache-Control: private, no-store`.
- Error: `Cache-Control: no-store`.

Response `200 OK`:

```json
{
  "data": {
    "id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "user_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
    "title": "My cat video",
    "description": "Cute cat",
    "duration_seconds": 45,
    "status": "READY",
    "likes_count": 12,
    "views_count": 340,
    "comments_count": 5,
    "created_at": "2025-01-01T12:00:00Z",
    "thumbnail_url": "https://r2.example.com/thumb/...",
    "hls_playlist_url": "https://api.example.com/api/videos/d3f4.../playlist.m3u8?token=...",
    "share_url": "https://api.example.com/v/d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "liked_by_me": false,
    "is_owner": false,
    "user": {
      "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
      "username": "alice",
      "display_name": "Alice Wonder",
      "avatar_url": "https://r2.example.com/avatars/alice.jpg",
      "is_private": false
    }
  }
}
```

`retry_count` hanya ada pada respons pemilik.

Error: `400` (UUID invalid), `401` (token invalid), `404`, `500`.

---

### `GET /v/:id`

Halaman **Open Graph** publik untuk pratinjau tautan (issue #120). Bukan endpoint JSON; mengembalikan HTML ringan dari gateway.

- Anonymous. Hanya video `READY` milik akun aktif non-privat; selain itu `404` tanpa metadata (judul tidak bocor).
- Memuat `og:title`, `og:description`, `og:image`, `og:type=video.other`, `og:url` kanonik, `twitter:card=summary_large_image`, dan `<link rel="canonical">`.
- Semua teks user di-escape HTML (anti-XSS).
- `og:image` menunjuk ke `GET /v/:id/thumbnail` (URL stabil, bukan presigned R2).
- Jika `PUBLIC_APP_URL` di-set, manusia diarahkan ke SPA (`PUBLIC_APP_URL/v/:id`) lewat JavaScript; crawler tetap mendapat metadata karena tidak menjalankan JS.
- `Cache-Control: public, max-age=60` pada `200`; `no-store` pada `404`.

### `GET /v/:id/thumbnail`

Thumbnail stabil untuk `og:image`. Anonymous, aturan visibilitas sama dengan `/v/:id`. Me-stream JPEG dari R2. `200` memakai `Cache-Control: public, max-age=86400, immutable`; `404` (tidak ada/ tidak boleh dilihat / tanpa thumbnail) memakai `no-store`.

---

### `GET /api/videos/:id/status`

Mengambil status processing video. Hanya pemilik video.

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": {
    "id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "status": "PROCESSING",
    "retry_count": 0,
    "duration_seconds": null
  }
}
```

Jika sudah `READY`, response:

```json
{
  "data": {
    "id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "status": "READY",
    "retry_count": 0,
    "duration_seconds": 45
  }
}
```

Error: `401`, `404` (jika bukan owner / tidak ditemukan), `500`.

---

### `GET /api/videos/:id/playlist.m3u8`

Mengembalikan HLS playlist yang sudah di-rewrite. Setiap URL segmen di dalam playlist adalah presigned URL R2.

Auth: bisa menggunakan header Bearer JWT, atau query parameter `?token=` jika client media player tidak bisa mengirim header.

Query parameter opsional: `?variant=480p|720p` untuk variant playlist (tanpa parameter → master playlist; nilai lain → `400 VALIDATION_ERROR`).

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

Content-Type: `application/vnd.apple.mpegurl`

```
#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:6
#EXT-X-MEDIA-SEQUENCE:0
#EXTINF:6.0,
https://r2.example.com/hls/<user_id>/<video_id>/segment0.ts?X-Amz-...
#EXTINF:6.0,
https://r2.example.com/hls/<user_id>/<video_id>/segment1.ts?X-Amz-...
#EXT-X-ENDLIST
```

Error: `401`, `404` (bukan owner / video tidak ditemukan — anti-enumerasi, bukan 403), `500`.

---

### `GET /api/videos/:id/download` (issue #121)

Mengembalikan URL presigned berumur pendek untuk artefak MP4 khusus download. **Wajib login** (anonymous tidak boleh download).

Aturan status:

| Kondisi | Status |
|---|---|
| Video tidak ada / tidak terlihat oleh viewer (termasuk owner privat non-follower, non-`READY` untuk non-owner) | `404 NOT_FOUND` (identik, anti-enumerasi) |
| Video terlihat, tetapi owner mematikan `allow_download` dan viewer bukan owner | `403 DOWNLOAD_DISABLED` |
| Video terlihat, tetapi status bukan `READY` (khusus owner) atau `download_key` belum ada / objek hilang | `409 DOWNLOAD_NOT_READY` |
| Sukses | `200` + envelope di bawah |

Catatan:
- Yang disajikan hanya artefak hasil transcode `downloads/<video_id>/video.mp4` (H.264/AAC, faststart). `source.mp4`, `r2_key`, dan object key R2 tidak pernah dikembalikan.
- `Content-Disposition: attachment; filename="<judul-aman>-<8-char-id>.mp4"` ditanam di signature presigned; nama file dibersihkan dari karakter non-ASCII/path/CR-LF.
- TTL URL: `DOWNLOAD_URL_TTL` (default `5m`). Rate limit per user: `DOWNLOAD_RATE_LIMIT_PER_HOUR` (default 20/jam, burst 5) pada bucket terpisah dari limiter auth umum.
- Download dicatat sebagai structured log (video, user, owner, ukuran); tidak ada kolom `downloads_count`.

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": {
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "download_url": "https://r2.example.com/downloads/d3f4.../video.mp4?X-Amz-...",
    "filename": "My-cat-video-d3f4c9e4.mp4",
    "size_bytes": 10485760,
    "expires_in_seconds": 300
  }
}
```

Error: `400` (UUID invalid), `401`, `403 DOWNLOAD_DISABLED`, `404`, `409 DOWNLOAD_NOT_READY`, `429`, `500`.

---

### `PATCH /api/videos/:id/download-permission` (issue #121)

Switch download per-video. Hanya pemilik. Non-owner, id tidak ada, dan video `DELETED` semuanya `404` (anti-enumerasi).

Request body:

```json
{
  "allow_download": false
}
```

`allow_download` wajib ada (boolean); field hilang → `400 VALIDATION_ERROR`.

Response `200 OK`:

```json
{
  "data": {
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "allow_download": false
  }
}
```

Error: `400`, `401`, `404`, `500`.

---

### `DELETE /api/videos/:id`

Menghapus video. Hanya pemilik video.

Status video diubah menjadi `DELETED` dan `deleted_at` diisi. Cleanup R2 berjalan maksimal 1×24 jam.

Headers:

```
Authorization: Bearer <access_token>
```

Response `204 No Content`.

Error: `401`, `404` (bukan owner / tidak ditemukan — anti-enumerasi, bukan 403), `500`.

---

## 5. Feed

### `GET /api/feed/home`

**Auth: OPSIONAL (Fitur A, 2026-11-26).** Endpoint berada di LUAR grup auth `/api` dan memakai `middleware.AuthenticateOptional`:

- **Tanpa header `Authorization`** → anonim: public timeline berisi video `READY` dari akun aktif **non-privat** saja. Semua `liked_by_me=false`, `is_owner=false`. Akun privat TIDAK pernah muncul untuk anonim.
- **Token valid** → feed personal (perilaku lama TIDAK berubah): video `READY` dari user yang di-follow requester + user publik; video milik requester sendiri di-exclude.
- **Header ADA tapi token tidak valid/kedaluwarsa** → `401` fail-closed (tidak pernah turun ke anonim).

Respons memakai header `Vary: Authorization` (ditambahkan, bukan menimpa `Vary: Origin` dari nginx). Endpoint memakai limiter gabungan per-user/per-IP (lihat SEC-09): `FEED_RATE_LIMIT_PER_MIN` (default 120/menit, burst anonim 40).

Query Parameters:

| Nama | Tipe | Keterangan |
|---|---|---|
| `limit` | integer | Default 20, max 50 |
| `cursor` | string | Opsional |

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": [
    {
      "id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
      "user_id": "9f7d3c86-....",
      "title": "Hello world",
      "description": "First video",
      "duration_seconds": 30,
      "status": "READY",
      "retry_count": 0,
      "likes_count": 2,
      "views_count": 50,
      "comments_count": 1,
      "created_at": "2025-01-01T12:00:00Z",
      "thumbnail_url": "https://r2.example.com/thumb/...",
      "hls_playlist_url": "https://api.example.com/api/videos/d3f4.../playlist.m3u8?token=...",
      "liked_by_me": false,
      "is_owner": false,
      "user": {
        "id": "9f7d3c86-....",
        "username": "bob",
        "display_name": "Bob",
        "avatar_url": "https://r2.example.com/avatars/bob.jpg",
        "is_private": false
      }
    }
  ],
  "pagination": {
    "next_cursor": null
  }
}
```

Error: `400`, `401`, `500`.

---

### `GET /api/feed/for-you`

**Auth: OPSIONAL.** Endpoint berada di luar grup auth `/api` dan memakai
`middleware.AuthenticateOptional` dengan semantik yang sama seperti
`/api/feed/home`:

- **Tanpa header `Authorization`** → anonim: kandidat adalah video `READY` dari
  akun aktif non-privat. Skor memakai popularity + freshness + jitter saja.
- **Token valid** → kandidat sama ditambah video dari akun privat yang
  di-follow, dan skor menambah topic affinity, author affinity, serta seen
  penalty. Video milik viewer sendiri selalu di-exclude.
- **Header ADA tapi token tidak valid/kedaluwarsa** → `401` fail-closed.

`/api/feed/home` **tetap kronologis dan tidak berubah**; personalisasi hanya
ada di endpoint ini. Respons memakai `Vary: Authorization` dan bucket rate
limit opsional terpisah dengan konfigurasi `FEED_RATE_LIMIT_PER_MIN` (default
120/menit, burst anonim 40), sehingga refresh `/for-you` tidak menghabiskan
kuota `/home`.

Query Parameters:

| Nama | Tipe | Keterangan |
|---|---|---|
| `limit` | integer | Default 10, max 20. Nilai >20 di-cap ke 20. |
| `cursor` | string | Opsional; ambil dari `pagination.next_cursor`. Jangan dibuat manual. |

Cursor menyimpan **offset, seed ranking, dan `as_of`** dalam bentuk opaque
base64url. Seed dan `as_of` dibekukan selama satu sesi pagination supaya
halaman 2 dan seterusnya memberi urutan yang sama dengan halaman 1. Offset
maksimum 200; cursor rusak atau offset di luar rentang → `400`.

Response `200 OK` — bentuk sama dengan `/api/feed/home`, item adalah
`VideoObject`. Field `score` **tidak** diekspos:

```json
{
  "data": [
    {
      "id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
      "user_id": "9f7d3c86-....",
      "title": "Hello world",
      "status": "READY",
      "likes_count": 2,
      "views_count": 50,
      "comments_count": 1,
      "created_at": "2025-01-01T12:00:00Z",
      "liked_by_me": false,
      "is_owner": false,
      "user": { "id": "9f7d3c86-....", "username": "bob" }
    }
  ],
  "pagination": {
    "next_cursor": "MTB8MDAwMDAwMDAwMDAwMDAwMHwyMDI2LTEyLTA1VDAwOjAwOjAwWg"
  }
}
```

`next_cursor` hanya muncul jika halaman penuh dan offset berikutnya masih
≤200; halaman terakhir mengembalikan `null`.

**Formula ranking (satu query PostgreSQL, tanpa Redis/worker/ML):**

```
score = (0.45*interest + 0.30*popularity + 0.20*freshness + 0.05*jitter)
        * seen_penalty

interest   = 0.8 * (1 - exp(-min(topic_score, 50) / 10)) + 0.2 * author_affinity
popularity = clamp01(ln(1 + likes + 2*comments) / ln(51))
freshness  = clamp01(exp(-umur_hari / 7))
jitter     = deterministik 0..1 dari hashtextextended(seed_key || ':' || video_id, seed)
seen_penalty = 0.85 jika viewer sudah punya event tonton untuk video itu, selain itu 1
```

`topic_score` menjumlahkan bobot tag dari like/view viewer, dan tiap video
sumber dinormalisasi dengan jumlah hashtag-nya sendiri. `views_count`
sengaja **tidak** dipakai karena masih inflatable. Like dan event tonton
berpengaruh pada request berikutnya, tanpa precompute.

**Deviasi roadmap (issue #62/P0-6 dan #63/P0-7):**

- #62 mengusulkan endpoint batch `POST /api/videos/views` plus
  `completion_count`. PR ini **tidak** menambah endpoint/kolom itu; ia
  memperluas endpoint yang sudah ada dengan telemetri opsional dan mencatat
  event per view secara best-effort. `views_count` tetap bisa diinflasi
  (perilaku lama dipertahankan agar tidak breaking), karena itu ranking tidak
  memakainya.
- #63 mengusulkan perubahan semantik `/api/feed/home` dan komponen completion
  yang bergantung pada #62. PR ini **tidak** mengubah `/feed/home`; ia
  menambah `/api/feed/for-you` dengan formula di atas. Karena #62 belum
  merged, tidak ada `completion_count`; sebagai gantinya popularity
  (likes/comments) + interest (hashtag/author) + freshness + jitter.
- Konsekuensi: ranking tetap 100% gratis, memakai Postgres/runtime yang ada,
  tanpa container baru, Redis, Elasticsearch, atau layanan berbayar.

Error: `400` (cursor/limit tidak valid), `401`, `500`.

---

## 6. Follow

### `POST /api/users/:id/follow`

Follow user lain. Idempotent: jika sudah follow, tetap `200 OK`.

Headers:

```
Authorization: Bearer <access_token>
```

Tidak ada request body.

Response `200 OK`:

```json
{
  "data": {
    "follower_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
    "followee_id": "9f7d3c86-....",
    "is_following": true,
    "created_at": "2025-01-01T12:10:00Z"
  }
}
```

Error:
- `400 SELF_FOLLOW_NOT_ALLOWED` — follow diri sendiri.
- `401`
- `404` — target user tidak ditemukan / non-aktif.
- `500`

---

### `DELETE /api/users/:id/follow`

Unfollow user. Idempotent: jika belum follow, tetap `200 OK`.

Headers:

```
Authorization: Bearer <access_token>
```

Tidak ada request body.

Response `200 OK` (`created_at` kosong `""` — tidak ada row untuk diambil timestamp-nya):

```json
{
  "data": {
    "follower_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
    "followee_id": "9f7d3c86-....",
    "is_following": false,
    "created_at": ""
  }
}
```

Error: `401`, `404`, `500`.

---

### `GET /api/users/:id/followers`

List followers dari seorang user.

Query Parameters:

| Nama | Tipe | Keterangan |
|---|---|---|
| `limit` | integer | Default 20, max 50 |
| `cursor` | string | Opsional |

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": [
    {
      "user": {
        "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
        "username": "alice",
        "display_name": "Alice Wonder",
        "avatar_url": "https://r2.example.com/avatars/alice.jpg",
        "is_private": false
      },
      "created_at": "2025-01-01T11:00:00Z"
    }
  ],
  "pagination": {
    "next_cursor": null
  }
}
```

Error: `400`, `401`, `404`, `500`.

---

### `GET /api/users/:id/following`

List following dari seorang user.

Query Parameters:

| Nama | Tipe | Keterangan |
|---|---|---|
| `limit` | integer | Default 20, max 50 |
| `cursor` | string | Opsional |

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": [
    {
      "user": {
        "id": "9f7d3c86-....",
        "username": "bob",
        "display_name": "Bob",
        "avatar_url": "https://r2.example.com/avatars/bob.jpg",
        "is_private": false
      },
      "created_at": "2025-01-01T11:30:00Z"
    }
  ],
  "pagination": {
    "next_cursor": null
  }
}
```

Error: `400`, `401`, `404`, `500`.

---

## 7. Like

### `POST /api/videos/:id/like`

Like video. Idempotent: jika sudah like, tetap `200 OK` dengan `liked: true`.

Video harus berstatus `READY` dan boleh diakses requester.

Headers:

```
Authorization: Bearer <access_token>
```

Tidak ada request body.

Response `200 OK`:

```json
{
  "data": {
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "liked": true,
    "likes_count": 13
  }
}
```

Error:
- `401`
- `404` — video tidak ditemukan / tidak bisa diakses. (Catatan: video non-READY untuk non-owner juga 404 via anti-enumerasi; kode tidak lagi mengembalikan `409 VIDEO_NOT_READY`.)
- `500`

---

### `DELETE /api/videos/:id/like`

Unlike video. Idempotent: jika belum like, tetap `200 OK` dengan `liked: false`.

Headers:

```
Authorization: Bearer <access_token>
```

Tidak ada request body.

Response `200 OK`:

```json
{
  "data": {
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "liked": false,
    "likes_count": 12
  }
}
```

Error: `401`, `404`, `500`.

---

## 8. Comment

### `POST /api/videos/:id/comments`

Membuat comment pada video.

Headers:

```
Authorization: Bearer <access_token>
Content-Type: application/json
```

Request body:

```json
{
  "content": "Nice video!"
}
```

Response `201 Created`:

```json
{
  "data": {
    "id": "c0ffe-1234-....",
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "user_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
    "parent_id": null,
    "content": "Nice video!",
    "created_at": "2025-01-01T12:05:00Z",
    "user": {
      "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
      "username": "alice",
      "display_name": "Alice Wonder",
      "avatar_url": "https://r2.example.com/avatars/alice.jpg",
      "is_private": false
    }
  }
}
```

Error:
- `400 VALIDATION_ERROR` — content kosong / lebih dari 1000 karakter.
- `401`
- `404` — video tidak ditemukan / tidak bisa diakses (video non-READY juga 404, anti-enumerasi).
- `500`

---

### `GET /api/videos/:id/comments`

List comment pada video. Mengembalikan semua comment termasuk reply secara flat, diurutkan `created_at DESC`.

Query Parameters:

| Nama | Tipe | Keterangan |
|---|---|---|
| `limit` | integer | Default 20, max 50 |
| `cursor` | string | Opsional |

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": [
    {
      "id": "c0ffe-1234-....",
      "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
      "user_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
      "parent_id": null,
      "content": "Nice video!",
      "created_at": "2025-01-01T12:05:00Z",
      "user": {
        "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
        "username": "alice",
        "display_name": "Alice Wonder",
        "avatar_url": "https://r2.example.com/avatars/alice.jpg",
        "is_private": false
      }
    }
  ],
  "pagination": {
    "next_cursor": null
  }
}
```

Error: `400`, `401`, `404`, `500`.

---

### `DELETE /api/comments/:id`

Menghapus comment. Hanya pemilik comment. Jika comment adalah parent, semua reply ikut terhapus oleh `ON DELETE CASCADE`.

Headers:

```
Authorization: Bearer <access_token>
```

Response `204 No Content`.

Error: `401`, `404` (bukan owner / tidak ditemukan — anti-enumerasi, bukan 403), `500`.

---

### `POST /api/comments/:id/reply`

Membalas comment. Parent comment harus ada dan videonya tetap bisa diakses.

Headers:

```
Authorization: Bearer <access_token>
Content-Type: application/json
```

Request body:

```json
{
  "content": "I agree!"
}
```

Response `201 Created`:

```json
{
  "data": {
    "id": "reply-1234-....",
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "user_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
    "parent_id": "c0ffe-1234-....",
    "content": "I agree!",
    "created_at": "2025-01-01T12:07:00Z",
    "user": {
      "id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
      "username": "alice",
      "display_name": "Alice Wonder",
      "avatar_url": "https://r2.example.com/avatars/alice.jpg",
      "is_private": false
    }
  }
}
```

Error:
- `400 VALIDATION_ERROR`
- `401`
- `404` — parent comment tidak ditemukan / video tidak bisa diakses (video non-READY juga 404, anti-enumerasi).
- `500`

---

## 9. View Tracking

### `POST /api/videos/:id/view`

Increment `views_count`. Tidak ada deduplication per user; setiap panggilan dihitung.

Video harus berstatus `READY` dan boleh diakses requester. Sejak FYP, body
**opsional** boleh membawa telemetri tonton; body kosong tetap berperilaku
seperti sebelumnya.

Headers:

```
Authorization: Bearer <access_token>
Content-Type: application/json   (hanya jika mengirim body)
```

Request body (opsional):

```json
{
  "watch_time_ms": 4200,
  "completed": true
}
```

| Field | Tipe | Keterangan |
|---|---|---|
| `watch_time_ms` | integer | Opsional, 0..86400000 (24 jam). Di luar rentang → `400`. |
| `completed` | boolean | Opsional, true jika ditonton sampai selesai. |

Body tidak divalidasi sebagai wajib: POST tanpa body tetap `200`. Telemetri
disimpan best-effort ke `video_view_events` **setelah** `IncrementViews`
berhasil; kegagalan insert tidak mengubah respons sukses atau menurunkan
`views_count`. Request dengan `watch_time_ms` tidak valid ditolak sebelum
counter bertambah.

Response `200 OK`:

```json
{
  "data": {
    "video_id": "d3f4c9e4-8b2a-4f5e-9c0d-abcdef123456",
    "views_count": 341
  }
}
```

Error:
- `400` — body/waktu tonton tidak valid.
- `401`
- `404` — video tidak ditemukan / tidak bisa diakses (video non-READY juga 404, anti-enumerasi).
- `500`

---

## 10. Notifikasi

### `GET /api/notifications`

List notifikasi untuk user yang sedang login.

Query Parameters:

| Nama | Tipe | Keterangan |
|---|---|---|
| `limit` | integer | Default 20, max 50 |
| `cursor` | string | Opsional |

Headers:

```
Authorization: Bearer <access_token>
```

Response `200 OK`:

```json
{
  "data": [
    {
      "id": "n-1234-....",
      "user_id": "3f7d3c86-a1b2-4e5f-9c0d-1234567890ab",
      "actor_id": "9f7d3c86-....",
      "type": "follow",
      "payload": {
        "username": "bob"
      },
      "is_read": false,
      "created_at": "2025-01-01T12:08:00Z"
    }
  ],
  "pagination": {
    "next_cursor": null
  }
}
```

Error: `400`, `401`, `500`.

---

### `PUT /api/notifications/read-all`

Menandai semua notifikasi user yang sedang login sebagai `is_read = true`.

Headers:

```
Authorization: Bearer <access_token>
```

Tidak ada request body.

Response `200 OK`:

```json
{
  "data": {
    "updated_count": 5
  }
}
```

Error: `401`, `500`.

---

## 11. Webhook Zitadel (Actions V2 Target)

### `POST /api/webhooks/zitadel`

Dipanggil oleh Zitadel Actions V2 saat event `user.removed` atau `user.deactivated` terjadi pada instance (di-bind lewat `SetExecution`, lihat LLD Plan Fase 0).

Headers:

```
Content-Type: application/json
ZITADEL-Signature: t=<timestamp>,v1=<hmac_hex>
```

Request body (format bawaan Actions V2, bukan skema custom):

```json
{
  "aggregateID": "336494809936035843",
  "aggregateType": "user",
  "resourceOwner": "336392597046099971",
  "instanceID": "336392597046034435",
  "version": "v2",
  "sequence": 1,
  "event_type": "user.removed",
  "created_at": "2025-01-01T12:20:00Z",
  "userID": "336392597046755331",
  "event_payload": { }
}
```

Behavior:
- `event_type == "user.removed"` → tombstone user lokal (`aggregateID`, fallback `userID`), nonaktifkan `is_active = false`, set `deleted_at`, hapus data relasional, enqueue cleanup R2.
- `event_type == "user.deactivated"` → set `is_active = false` untuk user terdampak.
- `event_type` lain yang ke-trigger tak sengaja → `400 WEBHOOK_EVENT_UNSUPPORTED`.

Verifikasi signature: HMAC-SHA256 atas string `"<unix-seconds>.<raw_body>"`, header `ZITADEL-Signature: t=<unix-seconds>,v1=<hex>`, toleransi timestamp 300 detik.

Response `200 OK` (tanpa field `event`; `sequence` bertipe number):

```json
{
  "data": {
    "status": "processed"
  }
}
```

Error:
- `400 WEBHOOK_EVENT_UNSUPPORTED`
- `401 WEBHOOK_INVALID_SIGNATURE`
- `429 RATE_LIMITED`
- `500`

---

## 12. Hashtag (issue #110)

Semua endpoint hashtag memakai **auth opsional** dengan semantik yang sama
seperti `/api/feed/home` dan `/api/search`: tanpa header = anonim (hanya
video publik), token valid = personal (video sendiri + akun privat yang
di-follow), token rusak = `401` fail-closed. Saat `HASHTAGS_ENABLED=false`,
keempat endpoint mengembalikan `404 NOT_FOUND`.

**Format tag:** `#` harus berada di awal teks atau setelah whitespace,
diikuti 1–100 rune `[\p{L}\p{N}_]`. Nama disimpan lowercase + NFC. Tag
`abc#def` dan fragment URL tidak dianggap hashtag. Maksimum 30 tag unik per
video; kelebihan diabaikan, caption tidak diubah. Metadata disimpan tanpa
`#` (contoh: `go`, bukan `#go`).

### `GET /api/hashtags/search`

Autocomplete prefix. Query: `q` (wajib; nama tanpa `#`) dan `limit`
(default 20, max 50). Hasil diurutkan jumlah video terlihat lalu nama.
Prefix yang mengandung karakter non-tag mengembalikan array kosong (bukan
`400`) agar UI autocomplete tidak berkedip error saat mengetik.

```json
{
  "data": [
    {"name": "golang", "videos_count": 12},
    {"name": "go", "videos_count": 3}
  ],
  "pagination": {"next_cursor": null}
}
```

### `GET /api/hashtags/trending`

Tag teratas berdasarkan jumlah video terlihat yang dibuat dalam 24 jam
terakhir. Query: `limit` (default 20, max 50). Hasil di-cache 60 detik per
scope viewer (anonim / user id).

### `GET /api/hashtags/:name`

Metadata satu tag. `videos_count` dihitung langsung dari video yang lolos
filter visibilitas, bukan counter denormalisasi. Nama tidak valid → `400
VALIDATION_ERROR`; tag tidak ada → `404 NOT_FOUND`.

```json
{"data": {"name": "go", "videos_count": 7}}
```

### `GET /api/hashtags/:name/videos`

List video satu tag, urut `created_at DESC, id DESC` dengan cursor opaque
(`shared.EncodeCursor`). Query: `limit` (default 20, max 50) dan `cursor`.
Setiap item adalah `VideoObject` lengkap (termasuk `hashtags`). Halaman
hashtag **memasukkan video milik viewer sendiri** (berbeda dari feed);
akun privat tetap hanya terlihat oleh owner/follower.

Error: `400 VALIDATION_ERROR`, `401`, `404 NOT_FOUND`, `429 RATE_LIMITED`,
`500`.

---

## 99. Utilitas & Dokumentasi

### `GET /healthz`

Health check gateway. Tanpa auth, di luar grup `/api`.

Response `200 OK`: `{"data":{"status":"ok"}}` (tanpa cek dependensi — verifier-retry safe).

Error: `500` (gateway internal).

---

### `GET /api/search`

**Auth: OPSIONAL (Fitur A, 2026-11-26).** Endpoint berada di LUAR grup auth `/api` dan memakai `middleware.AuthenticateOptional` (semantik sama dengan `/api/feed/home`: tanpa header = anonim, token valid = personal, token rusak = `401` fail-closed). Query Parameters:

| Nama | Tipe | Keterangan |
|---|---|---|
| `q` | string | Wajib, 1–100 karakter (rune count) |
| `type` | string | `all` (default) / `users` / `videos` |
| `limit` | integer | Default 20, max 50 |
| `cursor` | string | Opsional, offset-based (`offset:<n>` base64) |

Rules:
- Hanya akun aktif & video `READY` + `deleted_at IS NULL`.
- **Anonim**: hanya video dari akun publik; `liked_by_me=false`, `is_owner=false`; offset cursor dibatasi **maks 1000** (anti-scraping).
- **Viewer login**: video privat hanya muncul untuk owner; akun privat yang di-follow ikut muncul; offset maks 100000 (perilaku lama).
- Pencarian user: akun privat tetap muncul sebagai `UserSummary` (profil dasar publik, Q1) — video tetap dijaga aturan visibilitas.
- Exact-match username (case-insensitive) diberi ranking lebih tinggi.
- `%`/`_` di-escape (bukan wildcard).

Limiter gabungan per-user/per-IP (SEC-09): `SEARCH_RATE_LIMIT_PER_MIN` (default 60/menit, burst anonim 15).

Error: `400 VALIDATION_ERROR`, `401`, `429 RATE_LIMITED`, `500`.

---

### `GET /api/docs` (dan `/api/docs/swagger.json`, `/api/docs/oauth2-redirect.html`)

Swagger UI + spec + OAuth2 redirect helper. Tanpa auth (di-root Echo, luar grup `/api`), di-serve gateway via `go:embed` — perubahan docs butuh rebuild image.

Response `200 OK`: HTML / JSON / JS statis.
