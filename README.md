# Dewaloker Backend

API Go/Gin menyimpan sumber, draf, kutipan hasil ekstraksi, revisi, dan persetujuan di PostgreSQL. Layanan FastAPI menangani OCR dan ekstraksi. Aplikasi menyetujui draf di ruang kerja admin.

## Instalasi lokal

Clone dewaloker-fe, dewaloker-be, dan dewaloker-ai sebagai folder sejajar. Di dewaloker-be buat .env dari .env.example. Untuk membuat hash bcrypt interaktif, gunakan Apache htpasswd atau jalankan versi Docker berikut.

```sh
docker run --rm -it httpd:2.4-alpine htpasswd -nBC 12 admin
```

Salin bagian setelah **admin:** ke ADMIN_PASSWORD_HASH dengan tanda kutip tunggal. Pertahankan ADMIN_USERNAME=admin atau sesuaikan dengan akun yang dibuat. Kredensial akun memakai kata sandi yang dimasukkan ke htpasswd. Saat menjalankan lewat Docker Compose, koneksi internal PostgreSQL dan FastAPI ditetapkan oleh compose.yaml.

```sh
docker compose up --build
```

Jalankan frontend mengikuti README dewaloker-fe, lalu buka http://localhost:3000. Untuk menjalankan Go langsung, aktifkan PostgreSQL dan AI, set DATABASE_URL dan AI_BASE_URL di .env, lalu gunakan go run ./cmd/api. CORS_ORIGINS harus memuat origin frontend secara eksplisit. Set POSTGRES_HOST_PORT jika port 5432 sudah dipakai dan koneksi PostgreSQL dari host diperlukan.

## Kontrak HTTP

| Metode dan jalur | Kegunaan |
| --- | --- |
| POST /api/v1/session | JSON username dan password. Mengembalikan cookie sesi HttpOnly. |
| GET /api/v1/session | Mengembalikan pengguna yang aktif. |
| DELETE /api/v1/session | Mencabut sesi aktif. |
| GET /api/v1/drafts | Daftar dengan filter status, q, dan page. Maksimal 25 item per halaman. |
| POST /api/v1/drafts | Body text/plain, image/jpeg, atau image/png. Header X-Idempotency-Key berisi UUID. Nama gambar opsional lewat parameter name. |
| GET /api/v1/drafts/{id} | Draf, kutipan, penanda validasi, dan hingga lima kemiripan. |
| GET /api/v1/drafts/{id}/poster | Berkas JPG atau PNG yang tersimpan. |
| PUT /api/v1/drafts/{id} | Simpan JSON fields dan revision. |
| POST /api/v1/drafts/{id}/approve | Validasi ulang fields dan revision, kemudian simpan persetujuan. |

Fields memakai enam kunci position, company, location, requirements, deadline, dan application. Deadline berupa YYYY-MM-DD. Application memerlukan email, URL, nomor telepon, atau alamat penyerahan yang jelas. Error mengandung code dan message dalam objek error. Persetujuan yang gagal validasi mengembalikan HTTP 422 dengan error.issues, sedangkan revisi yang tertinggal mendapat HTTP 409. Peringatan duplikasi adalah bahan tinjauan admin.

Sesi berlangsung delapan jam. Cookie memakai Secure pada konfigurasi production. Endpoint kesehatan /health/live, /health/ready, dan /api/v1/status tetap tersedia untuk pemeriksaan layanan.

## Saran AI (opsional)

`POST /api/v1/drafts/{id}/suggestions` (perlu sesi admin) memakai Gemini untuk merapikan persyaratan dan cara melamar pada draf. `GET /api/v1/session` menyertakan `suggestions` untuk mengontrol tampilan tombol di frontend. Saran baru tersimpan setelah admin menerapkan dan menyimpannya. Backend memproses satu permintaan pada satu waktu dan mengembalikan 429 `suggestions_busy` saat sibuk.

Untuk mengaktifkan fitur lewat Docker Compose, isi `LLM_ENABLED=true` dan `GEMINI_API_KEY` di `.env`. Compose memberikan API key hanya ke layanan AI. Saat menjalankan layanan secara langsung, set `LLM_ENABLED=true` di kedua layanan dan `GEMINI_API_KEY` di layanan AI.

## Skema dan pemeriksaan

- Drafts menyimpan id, kunci idempotensi, hash input, enam isian JSONB, kutipan awal, peringatan, teks sumber, poster, status, revisi, serta waktu pembuatan, pembaruan, dan persetujuan.
- Sessions menyimpan hash token, versi kredensial akun, dan waktu kedaluwarsa.
- Migrasi sebagian besar bersifat aditif dan dijalankan dengan PostgreSQL advisory lock saat startup.
- Kegagalan ekstraksi tetap memungkinkan admin menyimpan draf dan mengisi kolom manual.

```sh
go vet ./...
go test ./...
docker compose config --quiet
```

Set TEST_DATABASE_URL ke PostgreSQL uji untuk menjalankan tes integrasi sesi, duplikasi, idempotensi, dan persetujuan. Untuk rilis via VPS, lihat [konfigurasi deploy](deploy/README.md).

## Katalog publik dan akun

GET /api/v1/jobs dan GET /api/v1/jobs/{id} mengembalikan lowongan terbit yang masih aktif. Filter daftar mencakup q, location, kind, page, dan map=1. Perubahan dari ruang HR muncul di katalog dan peta setelah dipublikasikan.

POST /api/v1/accounts membuat akun seeker atau hr. POST, GET, dan DELETE /api/v1/account/session mengelola cookie sesi publik. Akun HR mengakses /api/v1/hr/jobs untuk membuat dan mengubah lowongan sendiri. /api/v1/hr/poster mengisi rincian awal lewat OCR. Setiap lowongan publik memerlukan titik peta dan tujuan lamaran.

POST /api/v1/account/cv-review memeriksa sesi sebelum meneruskan file hingga 5 MB ke FastAPI. Berkas diproses sementara. Rekomendasi memakai kata kunci keterampilan dari hasil CV dan persyaratan lowongan aktif.

## Dasbor pelamar dan HR

Pelamar dapat menyimpan keterampilan melalui PUT /api/v1/account/skills dan melihat rekomendasi serta riwayat di GET /api/v1/account/candidate-dashboard. POST /api/v1/jobs/{id}/applications mengirim lamaran, dengan pilihan share_skills untuk membagikan keterampilan yang cocok. GET /api/v1/hr/applications menampilkan lamaran milik pemilik lowongan dan jumlah kecocokan baru. HR menandai lamaran dibaca melalui PUT /api/v1/hr/applications/{id}/read.

Pengguna yang sudah masuk bisa mencari dan mengikuti akun dari /api/v1/people. Chat langsung disimpan per pasangan akun dan hanya bisa dibaca serta ditulis oleh peserta. GET dan POST /api/v1/chat/threads/{id}/messages mendukung riwayat dan pengiriman pesan.
