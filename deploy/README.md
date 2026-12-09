# 🚀 Roompeak (PeaceParrot) — Deployment Guide

Dokumen panduan lengkap untuk deploy Roompeak Backend, WebRTC STUN/TURN (coturn), Cloudflare Tunnel, dan Reverse Proxy (Caddy/Nginx).

---

## 📑 Daftar Isi
1. [Struktur File Deployment](#struktur-file-deployment)
2. [Opsi 1: Quickstart dengan Docker Compose (Rekomendasi)](#opsi-1-quickstart-dengan-docker-compose-rekomendasi)
3. [Opsi 2: Baremetal / VPS dengan systemd & Nginx / Caddy](#opsi-2-baremetal--vps-dengan-systemd--nginx--caddy)
4. [Konfigurasi WebRTC STUN / TURN (coturn)](#konfigurasi-webrtc-stun--turn-coturn)
5. [Konfigurasi Cloudflare Tunnel](#konfigurasi-cloudflare-tunnel)
6. [Backup & Restore Database Otomatis](#backup--restore-database-otomatis)

---

## 📁 Struktur File Deployment

```text
Roompeak/
├── Dockerfile                          # Multi-stage production build (Go 1.24 + Alpine)
├── docker-compose.yml                  # Compose untuk Backend + coturn STUN/TURN
└── deploy/
    ├── README.md                       # Panduan deployment ini
    ├── caddy/
    │   └── Caddyfile                   # Reverse proxy dengan auto SSL Let's Encrypt
    ├── nginx/
    │   └── roompeak.conf               # Nginx reverse proxy + WebSocket headers
    ├── coturn/
    │   └── turnserver.conf             # Konfigurasi STUN/TURN relay server
    ├── cloudflare/
    │   ├── config.yml                  # Cloudflare named tunnel routing
    │   └── docker-compose.tunnel.yml   # Compose untuk daemon cloudflared
    ├── systemd/
    │   └── roompeak.service            # Unit systemd untuk Linux VPS
    └── scripts/
        ├── backup-db.sh                # Backup online SQLite WAL aman tanpa downtime
        └── restore-db.sh               # Restore snapshot database
```

---

## 🐳 Opsi 1: Quickstart dengan Docker Compose (Rekomendasi)

### 1. Buat file `.env`
Salin file `.env.example` menjadi `.env` di root direktori:
```bash
cp .env.example .env
```
Isi konfigurasi produksi:
```env
SESSION_TTL_DAYS=7
SERVER_PORT=8080
# Wajib agar voice bisa diakses dari luar host:
VOICE_UDP_PORT=50000
VOICE_PUBLIC_IPS=203.0.113.10   # IP publik VPS
```

Login memakai session token yang disimpan (dalam bentuk hash) di database, jadi tidak perlu `JWT_SECRET`. Logout mencabut token di server; ban mencabut semua sesi user tersebut.

### 2. Jalankan Container
```bash
docker compose up -d --build
```

### 3. Buat akun admin
Saat pertama start (database kosong), server menampilkan setup code di log:
```bash
docker compose logs app | grep "Invite Code field:" | tail -1
```
Buka aplikasi, pilih Register, lalu isi kolom **Invite Code** dengan setup code tersebut. Akun ini menjadi Admin, dan setup code tidak berlaku lagi setelahnya. User berikutnya butuh invite dari admin.

Kode acak dibuat ulang setiap restart sampai admin terdaftar, jadi selalu pakai yang terakhir. Kalau ingin menentukan sendiri, isi `ADMIN_SETUP_TOKEN` (16–128 karakter: huruf, angka, `-`, `_`) di `.env` sebelum start pertama; nilainya tidak akan dicetak di log.

### Lupa password
Admin (atau siapa pun) yang lupa password bisa di-reset dari server:
```bash
docker compose exec app /app/server reset-password <username>
# bare metal: cd /opt/roompeak && sudo -u roompeak ./server reset-password <username>
```
Perintah ini membuat password acak baru dan mengakhiri semua sesi user tersebut. User sendiri bisa ganti password di **Settings → Account Security**; sesi di perangkat lain ikut diakhiri.

Layanan yang aktif:
- **Backend API & WebSockets**: `http://localhost:8080`
- **Health Check**: `http://localhost:8080/health`
- **Voice media (SFU)**: port `50000/udp` (`VOICE_UDP_PORT`)
- **coturn STUN/TURN** (opsional, `docker compose --profile turn up -d`): port `3478` (UDP/TCP) & `49152-49999` (UDP relay)

---

## 🐧 Opsi 2: Baremetal / VPS dengan systemd & Nginx / Caddy

### 1. Build Binary untuk Linux
```bash
CGO_ENABLED=0 GOOS=linux go build -trimpath -o server ./cmd/server
```

### 2. Pasang ke VPS Linux
```bash
sudo useradd -r -s /bin/false roompeak
sudo mkdir -p /opt/roompeak /opt/roompeak/data /opt/roompeak/uploads
sudo cp server /opt/roompeak/
sudo cp -r migrations /opt/roompeak/
sudo cp -r deploy/scripts /opt/roompeak/scripts
sudo cp .env.example /opt/roompeak/.env
sudo chown -R roompeak:roompeak /opt/roompeak
```

### 3. Aktifkan systemd Service
```bash
sudo cp deploy/systemd/roompeak.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now roompeak
sudo systemctl status roompeak
```

### 4. Reverse Proxy dengan Caddy (Auto SSL)
Ganti `api.yourdomain.com` dan email di `deploy/caddy/Caddyfile`, lalu:
```bash
sudo cp deploy/caddy/Caddyfile /etc/caddy/Caddyfile
sudo systemctl reload caddy
```
Caddyfile meneruskan ke `127.0.0.1:8080`, jadi bisa dipakai untuk bare metal maupun Docker Compose (yang mem-publish backend hanya di localhost).

IP klien (untuk rate limit dan log) diambil dari `X-Forwarded-For`, tapi hanya dari proxy yang dipercaya:
- **Bare metal** dengan Caddy di mesin yang sama: set `TRUSTED_PROXIES=127.0.0.1,::1`.
- **Docker Compose**: biarkan kosong. Dari dalam container, Caddy di host dan Cloudflare Tunnel terlihat sebagai IP jaringan privat Docker, dan default-nya mempercayai loopback + jaringan privat.
- **Tanpa reverse proxy** (klien langsung ke server): set `TRUSTED_PROXIES=none`.

---

## 🎙️ Konfigurasi Voice (WebRTC SFU) & TURN (coturn)

Semua media voice lewat **satu port UDP** di backend (SFU), sehingga cukup satu port yang dibuka:

1. Set `VOICE_UDP_PORT` (mis. `50000`) dan buka `50000/udp` di firewall / security group.
2. Set `VOICE_PUBLIC_IPS` ke IP publik server. Ini wajib di Docker atau di balik NAT 1:1, karena tanpa ini server mengiklankan IP internal container yang tidak bisa dijangkau client.
3. (Opsional) TURN, untuk client yang jaringannya memblokir UDP (WiFi kantor/kampus):
   - Buat secret acak: `openssl rand -hex 32`, lalu isi `TURN_SECRET` di `.env`.
   - Isi `TURN_URLS`, mis. `turn:turn.example.com:3478?transport=udp,turn:turn.example.com:3478?transport=tcp`.
   - Ubah `realm` di [`deploy/coturn/turnserver.conf`](coturn/turnserver.conf), lalu jalankan `docker compose --profile turn up -d`.
   - Buka `3478/udp`, `3478/tcp`, dan `49152-49999/udp`.

   Backend memberi tiap client kredensial TURN sementara (berlaku 12 jam) lewat `GET /api/voice/ice-servers`, jadi tidak ada password TURN permanen yang tersebar. coturn dikonfigurasi menolak relay ke alamat private/loopback.

> Cloudflare Tunnel hanya meneruskan HTTP/WebSocket, tidak meneruskan UDP. Untuk voice, port UDP di atas tetap harus bisa dijangkau langsung (atau lewat TURN).

---

## ☁️ Konfigurasi Cloudflare Tunnel

Jika tidak ingin membuka port publik langsung atau server berada di balik IP dinamis / CGNAT:

1. Buat Tunnel di dashboard Cloudflare Zero Trust:
   ```bash
   cloudflared tunnel create roompeak-tunnel
   ```
2. Sesuaikan file [`deploy/cloudflare/config.yml`](file:///e:/Roompeak/deploy/cloudflare/config.yml) dengan UUID Tunnel kamu.
3. Jalankan Cloudflare Tunnel:
   ```bash
   docker compose -f deploy/cloudflare/docker-compose.tunnel.yml up -d
   ```

---

## 💾 Backup & Restore Otomatis

Backup mencakup **database** (memakai online backup SQLite, aman saat server jalan, dan dicek `integrity_check`) dan **folder uploads**. Backup yang lebih lama dari `BACKUP_RETENTION_DAYS` (default 14 hari) dihapus otomatis.

### Docker Compose
Service `backup` berjalan otomatis bersama `docker compose up -d` dan membuat backup setiap `BACKUP_INTERVAL_HOURS` (default 24 jam) ke volume `roompeak_backups`. Cek hasilnya:
```bash
docker compose logs backup
docker compose exec backup ls -lh /app/backups
```

### Bare metal (systemd timer, tiap jam 02:00)
```bash
sudo cp deploy/systemd/roompeak-backup.service deploy/systemd/roompeak-backup.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now roompeak-backup.timer
sudo systemctl start roompeak-backup.service   # uji sekali sekarang
```
Backup tersimpan di `/opt/roompeak/backups` (butuh `sqlite3` di host: `sudo apt install sqlite3`).

### Salin backup ke luar server
Backup di server yang sama ikut hilang kalau disk atau VPS-nya rusak. Salin rutin ke tempat lain, misalnya:
```bash
# Docker: ambil isi volume ke host, lalu kirim (rclone/scp/rsync)
docker compose cp backup:/app/backups ./backups
rclone copy ./backups remote:roompeak-backups
```

### Restore
Hentikan server dulu, lalu:
```bash
# Docker (--no-deps keeps the app stopped during the restore)
docker compose stop app backup
docker compose run --rm --no-deps --entrypoint /app/scripts/restore-db.sh backup \
  /app/backups/peace_parrot_backup_YYYYMMDD_HHMMSS.db.gz \
  /app/backups/peace_parrot_uploads_YYYYMMDD_HHMMSS.tar.gz
docker compose start app backup

# Bare metal
sudo systemctl stop roompeak
# DB_PATH / UPLOADS_DIR default to ./peace-parrot.db and ./uploads; set them if .env differs
cd /opt/roompeak && sudo -u roompeak ./scripts/restore-db.sh \
  backups/peace_parrot_backup_YYYYMMDD_HHMMSS.db.gz backups/peace_parrot_uploads_YYYYMMDD_HHMMSS.tar.gz
sudo systemctl start roompeak
```
Database dan arsip uploads dicek dulu sebelum apa pun diganti. Setelah restore, semua user harus login ulang (sesi lama dihapus supaya logout/ban yang terjadi setelah backup tidak ikut ter-undo). Argumen uploads boleh dihilangkan kalau hanya ingin me-restore database. Backup akan menolak jalan kalau ruang disk kurang dari 2× ukuran data.
