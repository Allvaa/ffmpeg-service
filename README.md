# ffmpeg-service

REST API tipis di atas FFmpeg, dibangun dengan Go + [Echo](https://echo.labstack.com/). Menerima argumen FFmpeg mentah sebagai array, menjalankan proses secara sinkron, men-stream log secara real-time (NDJSON), lalu menyimpan output ke storage lokal atau S3 compatible (AWS SDK v2).

## Konsep

- **Input**: URL remote (atau argumen apa pun yang dipahami FFmpeg), diteruskan langsung ke proses FFmpeg tanpa download perantara.
- **Output**: wajib memakai placeholder `{{output}}` pada `args`. Service menggantinya dengan path file sementara yang aman. Placeholder `{{workdir}}` juga tersedia.
- **Eksekusi**: sinkron. Respons HTTP berupa `application/x-ndjson` yang berisi event `start`, `log`, dan diakhiri `done`/`error`.
- **Hasil**: output disimpan lewat `Storage` (driver `local` atau `s3`). Untuk `s3`, `outputs[].url` berisi presigned URL dan `GET /v1/files/{id}` mengembalikan presigned URL baru (JSON, tanpa redirect); untuk `local` berisi proxy `GET /v1/files/{id}`.

## Endpoint

### `POST /v1/execute`

Header: `X-API-Key: <API_KEY>` atau `Authorization: Bearer <API_KEY>`.

```json
{
  "args": [
    "-hide_banner",
    "-i", "https://example.com/input.mp4",
    "-vn",
    "-acodec", "libmp3lame",
    "-y", "{{output}}"
  ],
  "output_name": "audio.mp3",
  "timeout_seconds": 300
}
```

`output_name` wajib diisi dan harus punya ekstensi (mis. `audio.mp3`); ekstensi menentukan format output dan request tanpa ekstensi ditolak `400`. `timeout_seconds` opsional (default `DEFAULT_TIMEOUT`, maksimum `MAX_TIMEOUT`).

Response NDJSON:

```json
{"type":"start","job_id":"..."}
{"type":"log","job_id":"...","stream":"stderr","line":"ffmpeg version 8.1.1 ..."}
{"type":"done","job_id":"...","exit_code":0,"duration_ms":1234,"outputs":[{"id":"...","name":"audio.mp3","size":12345,"content_type":"audio/mpeg","url":"https://s3.example.com/bucket/outputs/...","expires_at":"2026-11-22T09:30:00Z"}]}
```

Jika FFmpeg gagal, event terakhir `{"type":"done","exit_code":1,"error":"..."}`. Jika timeout, `{"type":"error","error":"job timed out after 5m0s"}`.

Dengan `STORAGE_DRIVER=s3`, `outputs[].url` adalah presigned GET URL (berlaku selama `S3_PRESIGN_TTL`) dan disertai `expires_at`. Presigned URL bisa diakses tanpa API key. Endpoint `GET /v1/files/{id}` dilindungi API key; hanya driver `local` yang mem-proxy byte file.

### `GET /v1/files/{id}`

Perlu API key yang sama. Untuk driver `s3`, `{id}` adalah nama output (`output_name`); endpoint ini tidak redirect dan tidak proxy: langsung mengembalikan JSON berisi presigned URL baru.

```json
{"id":"...","name":"audio.mp3","size":12345,"content_type":"audio/mpeg","url":"https://s3.example.com/...","expires_at":"2026-11-22T09:30:00Z"}
```

Untuk driver `local`, endpoint mengembalikan file (mendukung `Range`/resume).

### `GET /healthz`

Tanpa autentikasi.

## Menjalankan

```bash
cp .env.example .env
go run ./cmd/server
```

Untuk dev, `.env` di current directory dimuat otomatis via `godotenv.Load()` selama `APP_ENV` bukan `production`/`prod`. Variabel environment yang sudah ada tidak ditimpa, jadi aman untuk override dari shell. Di produksi/Docker, set `APP_ENV=production` dan gunakan env biasa.

Atau dengan Docker:

```bash
API_KEY=secret make up
```

### Menggunakan S3 compatible

```bash
export STORAGE_DRIVER=s3
export S3_ENDPOINT=http://localhost:9000   # MinIO; kosongkan untuk AWS S3
export S3_BUCKET=ffmpeg-outputs
export S3_REGION=us-east-1
export S3_ACCESS_KEY=minioadmin
export S3_SECRET_KEY=minioadmin
export S3_PREFIX=outputs/                  # opsional
export S3_USE_PATH_STYLE=true              # default true bila S3_ENDPOINT di-set
export S3_PRESIGN_TTL=15m                  # masa berlaku presigned URL
export S3_PUBLIC_ENDPOINT=https://s3.example.com  # opsional: host yang di-sign untuk client
go run ./cmd/server
```

Output diunggah ke key `<prefix><output_name>` (multipart otomatis via transfer manager) lalu handler mengembalikan presigned GET URL, sehingga nama file di bucket/URL sama dengan `output_name`. Konsekuensinya, dua job dengan `output_name` yang sama akan saling menimpa. `GET /v1/files/{id}` mengembalikan presigned URL baru (JSON, tanpa redirect) untuk driver `s3` (`id` = nama output), atau file langsung untuk driver `local`. Jika `S3_ACCESS_KEY`/`S3_SECRET_KEY` kosong, default credential chain AWS (env/shared config/IAM role) dipakai. Endpoint tanpa skema otomatis memakai `http://`.

`S3_PUBLIC_ENDPOINT` berguna saat service mengakses MinIO via hostname internal (mis. `http://minio:9000`) tetapi client harus mengunduh lewat host publik. URL di-sign memakai endpoint publik, sementara upload/download internal tetap memakai `S3_ENDPOINT`.

## Contoh

```bash
curl -N -X POST http://localhost:8080/v1/execute \
  -H "X-API-Key: secret" \
  -H "Content-Type: application/json" \
  -d '{
    "args": [
      "-hide_banner",
      "-f", "lavfi", "-i", "sine=frequency=440:duration=3",
      "-y", "{{output}}"
    ],
    "output_name": "tone.mp3"
  }'
```

Unduh hasil:

```bash
curl -OJ -H "X-API-Key: secret" http://localhost:8080/v1/files/<id>
```

## Konfigurasi

| Env | Default | Keterangan |
| --- | --- | --- |
| `APP_ENV` | kosong | Jika `production`/`prod`, `.env` tidak dimuat otomatis |
| `ADDR` | `:8080` | Alamat listen |
| `API_KEY` | kosong | Jika kosong, autentikasi nonaktif (hanya untuk dev) |
| `FFMPEG_BIN` | `ffmpeg` | Path binary FFmpeg |
| `MAX_CONCURRENCY` | `2` | Jumlah job paralel; lebih dari itu → `429` |
| `DEFAULT_TIMEOUT` | `5m` | Timeout default per request |
| `MAX_TIMEOUT` | `15m` | Batas atas `timeout_seconds` |
| `TEMP_ROOT` | `$TMPDIR/ffmpeg-service` | Lokasi working dir sementara (path relatif di-resolve ke absolut) |
| `STORAGE_DRIVER` | `local` | `local` atau `s3` |
| `STORAGE_LOCAL_DIR` | `./data` | Direktori penyimpanan output lokal |
| `STORAGE_PUT_TIMEOUT` | `15m` | Batas waktu penyimpanan/upload output |
| `S3_ENDPOINT` | kosong | Endpoint S3 compatible (kosong = AWS S3) |
| `S3_BUCKET` | — | Wajib saat `STORAGE_DRIVER=s3` |
| `S3_REGION` | `us-east-1` | Region |
| `S3_ACCESS_KEY` | kosong | Static access key; kosong = default AWS chain |
| `S3_SECRET_KEY` | kosong | Static secret key; kosong = default AWS chain |
| `S3_PREFIX` | kosong | Prefix key objek, mis. `outputs/` |
| `S3_USE_PATH_STYLE` | `true` jika endpoint di-set | Path-style addressing (umum untuk MinIO/S3 compatible) |
| `S3_PUBLIC_ENDPOINT` | kosong | Endpoint yang dipakai untuk men-sign presigned URL (default sama dengan `S3_ENDPOINT`) |
| `S3_PRESIGN_TTL` | `15m` | Masa berlaku presigned URL (maksimum 168h) |

## Catatan keamanan

- Argumen dieksekusi langsung via `exec` (tanpa shell) dan divalidasi panjang/karakternya, tetapi ini tetap **raw command**. Pemanggil bisa membuat FFmpeg mengakses jaringan internal (SSRF) atau membaca file yang bisa dibaca user service.
- Gunakan API key, batasi akses jaringan, jalankan sebagai non-root/read-only container, dan jangan mengekspos ke publik tanpa lapisan tambahan.
- Output tidak punya TTL/cleanup otomatis: siapkan lifecycle policy di bucket S3, atau housekeeping untuk driver `local`.
- Kredensial S3 dibaca dari env/default credential chain AWS; jangan commit `.env` atau kredensial ke repo.
- Presigned URL melewati autentikasi API: siapa pun yang memegang URL dapat mengunduh sampai `expires_at`. Jaga TTL tetap pendek dan gunakan bucket policy yang sesuai.

## Pengembangan

```bash
make test
make vet
make build
```
