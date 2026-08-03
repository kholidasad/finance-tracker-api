# Finance tracker backend

Backend Go buat finance tracker: REST API (dipakai mobile app) + Discord bot buat input transaksi cepat. Keduanya share satu database yang sama lewat `internal/service`.

## 1. Setup awal

```bash
cd backend
cp .env.example .env
docker compose up -d          # jalanin postgres lokal
go mod tidy                   # download semua dependency
```

Isi `.env` kalau perlu ubah kredensial database. `JWT_SECRET` ganti ke string random buat production.

## 2. Jalanin API server

```bash
go run ./cmd/api
```

Server jalan di `http://localhost:8080`. Endpoint yang tersedia:

- `POST /auth/register` — `{ "email": "...", "password": "..." }`
- `POST /auth/login` — `{ "email": "...", "password": "..." }` → balikin `token`
- `GET /categories` — perlu header `Authorization: Bearer <token>`
- `POST /categories` — `{ "name": "makan", "type": "expense" }`
- `POST /transactions` — `{ "category_name": "makan", "type": "expense", "amount": 25000, "note": "kopi pagi" }`
- `GET /transactions?month=2026-08`
- `GET /transactions/summary?month=2026-08` — buat dashboard mobile: total per kategori, total income/expense, balance

## 3. Bikin Discord bot (step by step)

**a. Buat aplikasi Discord**
1. Buka https://discord.com/developers/applications
2. Klik **New Application**, kasih nama (misal "Finance Tracker Bot")
3. Di sidebar kiri, klik **Bot** → klik **Reset Token** / **Copy** buat ambil token bot. Simpan token ini, jangan di-share ke siapa pun.
4. Masih di halaman Bot, scroll ke **Privileged Gateway Intents**, aktifkan **Message Content Intent** (wajib, karena bot butuh baca isi pesan kayak `!out 25000 makan`)

**b. Invite bot ke server Discord kamu**
1. Di sidebar kiri klik **OAuth2** → **URL Generator**
2. Centang scope **bot**
3. Di bagian Bot Permissions, centang **Send Messages** dan **Read Message History**
4. Copy URL yang di-generate di bawah, buka di browser, pilih server Discord kamu, klik Authorize

**c. Jalanin bot-nya**
1. Isi `DISCORD_BOT_TOKEN` di file `.env` dengan token dari langkah a.3
2. Jalanin:
   ```bash
   go run ./cmd/discordbot
   ```
3. Bot bakal online di server kamu

**d. Cara pakai di Discord**
1. Register/login dulu lewat mobile app atau lewat `curl` ke `/auth/register`
2. Di channel Discord, ketik `!link emailkamu@example.com` buat hubungkan akun Discord ke akun app kamu
3. Setelah itu bisa langsung catat transaksi:
   - `!catat beli kopi 25k` → AI yang deteksi kategori, tipe (income/expense), dan nominal, termasuk singkatan kayak "25k"/"5jt"
   - `!out 25000 makan kopi pagi` → catat pengeluaran manual, nominal harus angka penuh
   - `!in 500000 gaji` → catat pemasukan manual
   - `!help` → lihat daftar perintah

> Catatan keamanan: `!link` di sini cuma cek email tanpa verifikasi password, karena ini project personal single-user. Kalau nanti mau dipakai banyak orang, tambahin flow verifikasi (misal kirim kode OTP dulu sebelum link berhasil).

## 4. Setup AI parsing (`!catat`) — gratis pakai Groq

`!catat` butuh API key dari Groq (ada free tier yang cukup generous, model-nya cepat banget karena jalan di hardware custom mereka).

1. Buka https://console.groq.com, sign up/login (bisa pakai akun Google)
2. Di sidebar klik **API Keys** → **Create API Key**, kasih nama bebas, copy key-nya
3. Isi ke `.env`:
   ```
   GROQ_API_KEY=gsk_xxxxxxxxxxxx
   GROQ_MODEL=llama-3.1-8b-instant
   ```
4. Restart bot: `go run ./cmd/discordbot`

Kalau `GROQ_API_KEY` kosong, bot tetap jalan normal tapi `!catat` bakal bilang fitur belum aktif — `!in`/`!out` manual tetap bisa dipakai sebagai fallback.

**Cara kerja guard-nya:**
- Model diminta balikin JSON dengan field `valid` — kalau pesannya bukan transaksi yang jelas (nominal atau kategori nggak kedeteksi), bot nolak dan kasih tau alasannya, bukan asal nyimpen data ngawur.
- Nominal hasil parse dicek ulang di kode Go (harus antara Rp100 – Rp1 miliar) sebelum masuk database — jadi kalaupun AI salah baca, nggak langsung ke-insert.
- Nama kategori dicocokkan pakai fuzzy matching (edit distance ≤ 2) ke kategori yang udah ada, jadi typo kecil kayak "mkn" tetap nyambung ke kategori "makan" yang udah ada, nggak bikin kategori baru terus-terusan.

## 5. Struktur proyek

```
backend/
├── cmd/
│   ├── api/main.go         # REST API server
│   └── discordbot/main.go  # Discord bot
├── internal/
│   ├── config/              # load .env
│   ├── database/            # koneksi + migration
│   ├── models/               # User, Category, Transaction
│   ├── service/               # logic dipakai bareng API & bot
│   ├── handlers/               # HTTP handler buat gin
│   └── middleware/              # JWT auth middleware
├── docker-compose.yml
└── .env.example
```

## 6. Next steps

- Tambah endpoint `PUT`/`DELETE` buat edit/hapus transaksi
- Tambah rate limiting di bot biar nggak di-spam
- Deploy: Railway, Fly.io, atau VPS + docker compose (Postgres bisa pakai managed service kayak Neon/Supabase)
