# Dewaloker Backend

Starter REST API dengan Go 1.27.4, Gin, GORM, dan PostgreSQL. Menyediakan konfigurasi environment, connection pool, CORS eksplisit, logging JSON, request ID, graceful shutdown, dan client layanan AI dengan timeout. Belum ada fitur domain, autentikasi, atau migrasi tabel produk.

## Menjalankan seluruh stack

Clone dewaloker-fe, dewaloker-be, dan dewaloker-ai pada direktori sejajar. Dari folder ini:

```sh
docker compose up --build
```

Compose menjalankan PostgreSQL pada localhost:5432, backend pada localhost:8080, dan AI pada localhost:8000. Backend menunggu health check database dan AI. Data PostgreSQL disimpan pada volume. Kredensial default Compose hanya untuk pengembangan lokal; jangan gunakan sebagai konfigurasi produksi. Jalankan frontend secara terpisah pada localhost:3000.

## Menjalankan Go secara lokal

```sh
cp .env.example .env
docker compose up -d db ai
go mod download
go run ./cmd/api
```

Toolchain minimum tercatat di go.mod. Go dengan GOTOOLCHAIN=auto akan mengambil versi yang dibutuhkan. Pastikan AI_BASE_URL mengarah ke alamat AI yang dapat dijangkau proses Go. Untuk menjalankan hanya server tanpa PostgreSQL, biarkan DATABASE_URL kosong. Pada mode tersebut /health/ready memberi HTTP 503 dan status database unavailable. DATABASE_URL wajib diisi pada APP_ENV=production.

Environment utama:

| Variabel | Fungsi |
| --- | --- |
| APP_ENV | development, test, atau production |
| HTTP_ADDR | Alamat listener, default :8080 |
| DATABASE_URL | DSN PostgreSQL |
| CORS_ORIGINS | Daftar origin eksplisit, dipisahkan koma |
| AI_BASE_URL | Alamat layanan FastAPI |
| AI_TIMEOUT | Timeout AI, default 2s, maksimal 30s |
| DB_MAX_OPEN_CONNS | Batas koneksi database |
| DB_MAX_IDLE_CONNS | Batas koneksi idle |

Variabel environment proses mengalahkan file .env. CORS wildcard ditolak. Trusted proxy dinonaktifkan; sesuaikan dengan proxy deployment yang memang dipercaya jika dibutuhkan. Aplikasi tidak mencetak DSN atau body request ke log.

## Endpoint

| Endpoint | Perilaku |
| --- | --- |
| GET /health/live | HTTP 200 selama server berjalan |
| GET /health/ready | HTTP 200 jika PostgreSQL dapat dijangkau, 503 jika tidak |
| GET /api/v1/meta | Identitas dan versi service |
| GET /api/v1/status | Status backend, database, dan layanan AI |

Status gabungan selalu mengembalikan kontrak JSON berisi tiga service. Kegagalan dependency ditandai unavailable. AI dianggap terhubung hanya jika endpoint readiness mengembalikan identitas dewaloker-ai dan status ok. Readiness AI pada starter belum menjamin tersedianya model inferensi.

## Struktur

- cmd/api: bootstrap dan lifecycle HTTP server.
- internal/config: parsing serta validasi environment.
- internal/database: koneksi GORM PostgreSQL dan connection pool.
- internal/aiclient: HTTP client untuk layanan AI.
- internal/httpapi: router, middleware, dan health handler.

Tambahkan model, repository, service, handler, dan migrasi eksplisit ketika fitur domain ditentukan. Starter tidak menjalankan AutoMigrate saat server mulai.

## Pengujian

```sh
go vet ./...
go test ./...
go build -o bin/api ./cmd/api
docker compose config --quiet
```

Gunakan `go test -race -cover ./...` pada lingkungan dengan C compiler yang mendukung race detector. Unit test mencakup konfigurasi, CORS, readiness, dependency failure, respons AI, dan timeout. GORM diuji dengan sqlmock; set TEST_DATABASE_URL untuk menjalankan pengujian koneksi PostgreSQL nyata. GitHub Actions menyediakan PostgreSQL 17, menjalankan pengujian integrasi dengan race detector, dan membangun Dockerfile.

Docker daemon lokal belum aktif saat pengerjaan, sehingga menjalankan Compose secara penuh dan build container diverifikasi melalui CI jika runner tersedia. Compose sudah diperiksa secara statis dengan docker compose config.
