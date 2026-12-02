# Akses Demo dari Laptop Lain (satu Wi-Fi)

Panduan ini untuk teman/reviewer yang memakai **laptop lain di jaringan Wi-Fi
yang sama**. Demo tetap berjalan di laptop Anda; laptop teman hanya membuka
browser.

> **Kalau WiFi Anda dan teman berbeda:** panduan LAN ini tidak akan bekerja.
> Alamat `192.168.x.x` hanya terlihat di jaringan lokal yang sama. Gunakan VPS
> dengan domain publik atau tunnel (mis. Tailscale/Cloudflare Tunnel) yang
> disetujui terpisah. Jika Anda pindah WiFi, Anda dan teman masih bisa memakai
> panduan ini hanya bila kembali berada di WiFi yang sama, lalu perbarui IP di
> `/etc/hosts` sesuai `hostname -I`.

> **Penting:** jangan pernah mengirim `rootCA-key.pem`. Yang dibagikan hanya
> `deploy/local/certs/ca/rootCA.pem`.

## 0. Syarat

- Kedua laptop terhubung ke **Wi-Fi/router yang sama**.
- Wi-Fi tidak mengaktifkan **AP/client isolation** (fitur yang memblokir
  perangkat saling terhubung). Jika ragu, pakai hotspot dari HP Anda.
- IP laptop Anda saat ini: **192.168.0.6** (bisa berubah setelah reconnect).
  Cek ulang dengan:

  ```bash
  hostname -I
  ```

  Ambil angka pertama, mis. `192.168.0.6`.

## 1. Di laptop teman: arahkan domain ke IP laptop Anda

Ganti `192.168.0.6` bila IP Anda berbeda.

### Windows (jalankan Notepad sebagai Administrator)

1. Klik Start → ketik `notepad` → klik kanan → **Run as administrator**.
2. Buka file:
   `C:\Windows\System32\drivers\etc\hosts`
3. Tambahkan di baris paling bawah:

   ```
   192.168.0.6 api.mokibox.my.id
   192.168.0.6 auth.mokibox.my.id
   192.168.0.6 chat.mokibox.my.id
   192.168.0.6 live.mokibox.my.id
   192.168.0.6 minio.mokibox.my.id
   ```

4. Simpan, lalu buka Command Prompt dan jalankan:

   ```bat
   ipconfig /flushdns
   ```

### macOS / Linux

```bash
sudo nano /etc/hosts
```

Tambahkan lima baris yang sama, simpan (`Ctrl+O`, Enter, `Ctrl+X`). Lalu:

```bash
# macOS
sudo dscacheutil -flushcache; sudo killall -HUP mDNSResponder
# Linux
sudo resolvectl flush-caches 2>/dev/null || true
```

## 2. Di laptop teman: percayai sertifikat lokal

Minta file `rootCA.pem` dari laptop Anda (path:
`deploy/local/certs/ca/rootCA.pem`), lalu impor:

### Firefox (semua OS)

1. **Settings → Privacy & Security → Certificates → View Certificates…**
2. Tab **Authorities → Import…**
3. Pilih `rootCA.pem`
4. Centang **Trust this CA to identify websites** → OK
5. Tutup semua jendela Firefox, buka lagi.

### Chrome / Edge di Windows

1. Klik dua kali `rootCA.pem` → **Install Certificate**
2. Pilih **Local Machine** → Next
3. **Place all certificates in the following store** → Browse →
   **Trusted Root Certification Authorities** → OK → Next → Finish
4. Restart Chrome/Edge.

### Chrome di macOS

1. Buka **Keychain Access** → **System** → seret `rootCA.pem` ke sana.
2. Klik dua kali sertifikat → **Trust** → **When using this certificate:
   Always Trust**.

## 3. Buka dari laptop teman

- Swagger: **https://api.mokibox.my.id/api/docs/**
- Demo: **https://api.mokibox.my.id/demo/**
- Chat: **https://api.mokibox.my.id/demo/chat.html** → klik
  **🔐 Masuk & Buka Chat**. Element sudah di-host di
  `https://chat.mokibox.my.id/` dan homeserver sudah terpasang otomatis.

Login memakai akun tes yang sama (`test1` / `MokiTest1-A`).

## 4. Yang bisa dan tidak bisa dari laptop teman

| Fitur | Status dari laptop lain |
|-------|--------------------------|
| Lihat Swagger + coba endpoint publik | Bisa |
| Login Zitadel / OAuth di Swagger | Bisa (domain sudah diarahkan) |
| Shop: browse, favorite, contact, upload foto | Bisa |
| Chat E2EE via Element | Bisa |
| Live: menonton HLS | Bisa |
| Live: publish WHIP/WHEP dari laptop teman | **Belum** — kandidat WebRTC masih 127.0.0.1/172.20.x. Diperlukan tambahan `webrtcAdditionalHosts` berisi IP LAN. |
| Live: publish RTMP dari OBS | Bisa (port TCP 1935 terbuka di LAN) |

Jika perlu publish WebRTC dari laptop teman, jalankan di laptop Anda:

```bash
# contoh, sesuaikan IP; sertakan juga domain agar kandidat HTTPS tetap ada
MTX_WEBRTCADDITIONALHOSTS=live.mokibox.my.id,192.168.0.6 docker compose \
  -f docker-compose.yml -f docker-compose.local.yml up -d mediamtx
```

lalu cek ulang kandidat di jawaban WHIP/WHEP.

## 5. Jika tidak bisa terhubung

1. Pastikan teman bisa `ping 192.168.0.6` dari laptopnya.
2. Pastikan tidak ada **AP isolation** di router.
3. Izinkan port di firewall laptop Anda (Docker biasanya sudah membuka, tetapi
   UFW aktif):

   ```bash
   sudo ufw allow 80/tcp
   sudo ufw allow 443/tcp
   sudo ufw allow 8189/udp
   sudo ufw allow 8890/udp
   sudo ufw allow 1935/tcp
   ```

4. Pastikan IP laptop Anda masih `192.168.0.6` (`hostname -I`); jika berubah,
   perbarui file hosts di laptop teman.

## 6. Jika teman berada di lokasi berbeda

Hosts + CA tidak cukup, karena IP `192.168.x.x` hanya berlaku di jaringan
lokal. Untuk akses jarak jauh diperlukan tunnel (mis. Cloudflare Tunnel atau
Tailscale) dengan domain + sertifikat publik. Itu membuka akses keluar dari
laptop Anda dan perlu keputusan terpisah — bukan bagian dari demo lokal ini.
