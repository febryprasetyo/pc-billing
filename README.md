# Kontrol PC (PC Billing)

Aplikasi kontrol PC Windows dari HP melalui Wi-Fi rumah (menggunakan Go single `.exe` + Web App/PWA ter-embed).

## Fitur Utama
- **Timer PC keseluruhan**: Preset 30/60 menit + input manual `1–240` menit, `+10 mnt`, `Jeda timer`, `Stop timer`. Saat waktu habis, media dijeda lalu PC **Sleep**.
- **Volume**: Slider Master Volume Windows (`0–100%`) + `Mute/Unmute` sinkron real-time.
- **YouTube**: 1-klik `Buka YouTube`, pencarian YouTube Data API v3 (`safeSearch=strict`) langsung di HP, klik video langsung memutar di PC (menggantikan video sebelumnya), `Putar/Jeda`, dan `Layar penuh`.
- **Kontrol PC**: `Lock Layar` (overlay penuh yang bisa di-unlock dari HP), `Lock Windows`, `Sleep`, dan `Shutdown` (dengan konfirmasi).
- **Keamanan**: Pairing hanya lewat QR Code sekali pakai (3 menit) yang dibuka dengan Password Master di PC, lalu dikonfirmasi dengan Password Master di HP. Akses HP dapat dicabut dari PC.

## Komponen
| Komponen | Lokasi | Jalan di | Fungsi |
|---|---|---|---|
| **Agen PC** (`pc-billing.exe`) | `cmd/pc-billing` | PC Windows target | Server + system tray, mengeksekusi kontrol (volume, lock, sleep, dll). Wajib. |
| **Gateway** (`pc-billing-gateway`) | `cmd/pc-billing-gateway` | Server Linux 24/7 | Reverse proxy ke agen + Wake-on-LAN agar PC yang sedang Sleep/Mati bisa dibangunkan dari HP. Opsional. |
| **Caddy** | `caddy/` | Server Linux 24/7 | Reverse proxy HTTPS (domain publik) di depan Gateway. Opsional. |

Alur paling sederhana (tanpa Gateway/Caddy): HP ↔ Wi-Fi rumah ↔ `pc-billing.exe` di PC Windows, langsung ke `http://<IP-PC>:8765`.

## 1. Build dari Source (di Linux / macOS)
Butuh Go >= 1.24 (lihat `go.mod`).
```bash
./scripts/build.sh
```
Hasilnya ada di:
- `dist/pc-billing.exe` — agen untuk PC Windows.
- `dist/pc-billing-gateway` — binary Linux untuk mode Gateway (opsional).

## 2. Memasang & Menjalankan Agen di PC Windows
1. Salin `pc-billing.exe` dan `scripts/setup-windows.ps1` ke satu folder di PC Windows (mis. `C:\Tools\pc-billing\`).
2. Klik kanan PowerShell -> **Run as Administrator**, lalu jalankan dari folder tersebut:
   ```powershell
   .\setup-windows.ps1
   ```
   Script ini akan:
   - Menambahkan firewall rule inbound untuk port `8765` (hanya dari subnet lokal).
   - Mendaftarkan Scheduled Task `PCBillingAgent` agar agen otomatis berjalan setiap kali user login (auto-restart bila crash).
   - Langsung menjalankan `pc-billing.exe`.
3. Klik kanan ikon **PC Billing** di System Tray -> **Pasangkan HP (QR Code)**.
   - Pertama kali, buat **Password Master**.
   - Masukkan password itu untuk menampilkan QR, scan dengan kamera HP.
   - Isi Password Master yang sama di HP, lalu pilih **Add to Home Screen** di browser HP agar jadi ikon PWA.
4. Klik kanan ikon Tray -> **Pengaturan** (perlu Password Master) untuk:
   - Mencabut akses HP yang sudah dipasangkan.
   - Mengubah Gateway/Public Base URL.
   - Mengisi YouTube Data API v3 Key.
   - Mengubah Password Master.

File konfigurasi & log agen tersimpan di `%APPDATA%\pc-billing\`:
- `config.json` — port, paired devices, hash password, dll.
- `pc-billing.log` — log pairing, pencabutan akses, dan perintah dari tiap HP.

Setelah langkah di atas, dari HP (di Wi-Fi yang sama) buka `http://<IP-LAN-PC>:8765`.

## 3. Mode Gateway + Bangunkan PC (Wake-on-LAN)
Dipakai bila ingin **membangunkan PC Windows yang sedang Sleep/Mati dari HP**, dan/atau mengakses PC dari luar rumah lewat server Linux 24/7.

Prasyarat di PC Windows: aktifkan **Wake-on-LAN** di BIOS dan di *Device Manager -> Ethernet Adapter -> Power Management*.

### 3a. Jalankan manual (binary)
```bash
./dist/pc-billing-gateway
```
Jalankan sekali agar membuat `~/.config/pc-billing/gateway.json`, lalu isi:
- `"target_url"`: alamat LAN PC Windows (mis. `"http://192.168.1.100:8765"`)
- `"target_mac"`: MAC address Ethernet PC Windows (mis. `"AA:BB:CC:DD:EE:FF"`)
- `"dist_dir"`: folder yang berisi `pc-billing.exe` (dipakai endpoint unduh `/download/pc-billing.exe`)

Jalankan ulang `./dist/pc-billing-gateway`, lalu buka `http://<IP-SERVER-LINUX>:8765` dari HP dan pasangkan HP seperti biasa saat PC Windows menyala. Saat PC Windows sleep/mati, tombol **Bangunkan PC** / **Nyalakan PC** otomatis muncul di HP.

### 3b. Jalankan dengan Docker
File `Dockerfile` dan `docker-compose.yml` di root repo ini membangun image untuk `pc-billing-gateway`.

```bash
# 1) Build & jalankan container (pertama kali akan langsung exit/restart
#    setelah membuat gateway.json default — ini normal)
docker compose up -d --build

# 2) Edit konfigurasi yang dibuat di volume "gateway_config"
docker compose exec gateway sh -c 'cat /data/.config/pc-billing/gateway.json' 2>/dev/null \
  || docker run --rm -v pc-billing_gateway_config:/data/.config/pc-billing busybox \
       cat /data/.config/pc-billing/gateway.json
```
Image dasarnya adalah `distroless` (tanpa shell), jadi edit `gateway.json` lewat volume langsung dari host, contoh:
```bash
# Cari lokasi volume di host
docker volume inspect pc-billing_gateway_config -f '{{ .Mountpoint }}'
```
Lalu edit file `gateway.json` di path tersebut (butuh `sudo`) dan isi minimal:
```json
{
  "listen_port": 8765,
  "target_url": "http://192.168.1.100:8765",
  "target_mac": "AA:BB:CC:DD:EE:FF",
  "broadcast_addr": "255.255.255.255:9",
  "dist_dir": "/data/dist",
  "token_hashes": []
}
```
Letakkan `pc-billing.exe` hasil build di `./dist/pc-billing.exe` (sudah ter-mount read-only ke `/data/dist` di container), lalu restart container agar config baru terbaca:
```bash
docker compose restart gateway
```
Catatan:
- `network_mode: host` dipakai supaya paket Wake-on-LAN (UDP broadcast) dan akses ke PC Windows di LAN jalan tanpa konfigurasi jaringan Docker tambahan. Jalankan di host Linux yang satu jaringan dengan PC Windows target.
- Cek log: `docker compose logs -f gateway`.

## 4. Reverse Proxy HTTPS dengan Caddy (Docker, opsional)
Dipakai bila ingin mengakses lewat domain publik + TLS otomatis (DNS challenge Cloudflare), di depan Gateway.

```bash
cd caddy
cp .env.example .env
# isi PC_DOMAIN dan CF_API_TOKEN (Cloudflare API Token dengan izin DNS Edit)
docker compose up -d --build
```
Caddy akan listen di port `8880` dan `reverse_proxy` ke `127.0.0.1:8765` (gateway harus sudah berjalan di host yang sama, lihat bagian 3).

## Ringkasan Topologi
```
HP  ---(internet/HTTPS)--->  Caddy (Docker, caddy/)
HP  ---(internet/HTTP)--->   pc-billing-gateway (Docker/binary, Wake-on-LAN)  --->  pc-billing.exe (PC Windows)
HP  ---(Wi-Fi rumah)----->   pc-billing.exe (PC Windows)   [langsung, tanpa gateway/caddy]
```

## Testing
```bash
go test ./...
```
