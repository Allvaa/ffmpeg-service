# AGENTS.md

Go REST wrapper around the `ffmpeg` binary. Single module `ffmpeg-service`, single entrypoint `cmd/server/main.go`; everything else lives in `internal/`.

## Commands

- `make build` -> `bin/ffmpeg-service` (CGO disabled, `-trimpath`)
- `make run` -> `go run ./cmd/server`
- `make test` -> `go test ./...` (requires `ffmpeg` on PATH for integration tests; they `t.Skip` if missing)
- `make vet`, `make fmt` (`gofmt -w .`), `make tidy`
- Single test: `go test ./internal/api -run TestExecuteStreamsAndServesOutput -v`
- Docker: `make up` / `make down`; runtime image installs `ffmpeg` (Dockerfile), runs as non-root with read-only rootfs.

## Architecture

- `internal/api`: Echo router/handlers. `POST /v1/execute` streams NDJSON synchronously (`start`, `log`, `done`/`error`); `GET /v1/files/:id`; `/healthz` is unauthenticated.
- `internal/ffmpeg/runner.go`: builds the job temp dir, substitutes `{{output}}`/`{{workdir}}`, runs `exec.CommandContext` with `Setpgid` and kills the whole process group on cancel. No shell is used.
- `internal/storage`: `Storage` interface plus `Statter` and `Presigner`. `local` writes `<id>` + `<id>.json`; `s3` uses keys `<prefix><output_name>` (sanitized; same-name outputs overwrite) and stores the name base64-encoded in object metadata `name`.
- `internal/config`: env parsing/validation.

## Behavior an agent will likely get wrong

- Outputs for `STORAGE_DRIVER=s3` are **direct presigned bucket URLs** (`storage.Presigner`). Clients download straight from the provider: no API key, no redirect, no proxy. `GET /v1/files/:id` for S3 returns JSON with a freshly presigned URL, not file bytes. Only the `local` driver proxies bytes.
- `S3_PUBLIC_ENDPOINT` is used *only when signing* URLs; uploads/HEADs still use `S3_ENDPOINT`. `UsePathStyle` defaults to true whenever `S3_ENDPOINT` is set.
- Presign TTL comes from `S3_PRESIGN_TTL`, validated to 1s..168h; `S3.Presign` clamps to the AWS 7-day max.
- Request contract: `args` must include `{{output}}`; `output_name` is required and must have an extension; unknown JSON fields are rejected; body max 1MB; args max 256 entries / 64KB. Over `MAX_CONCURRENCY` returns 429 + `Retry-After`.
- `output_name` is sanitized to its base name before being written. `{{output}}` points inside the per-job temp dir (`TEMP_ROOT`), which is removed after each job.
- Local file IDs are 32 hex chars from `crypto/rand` (`^[a-f0-9]{16,64}$`). For S3 the file ID/key is the sanitized `output_name`, so the presigned URL ends with that name and two jobs using the same `output_name` overwrite each other. Invalid names return `ErrInvalidID` (mapped to 400).
- S3 requires `S3_BUCKET`; `S3_ACCESS_KEY`/`S3_SECRET_KEY` must be set together or omitted (then AWS default credential chain is used).

## Env / runtime

- `.env` in the CWD is auto-loaded via `godotenv.Load()` **only when `APP_ENV` is not `production`/`prod`**, and does not override existing env vars. Docker Compose sets `APP_ENV=production`.
- `API_KEY` empty disables auth (dev only); `GET /v1/files/:id` uses the same API-key auth.
- `S3_ACCESS_KEY`/`S3_SECRET_KEY` empty means the AWS default credential chain (env/shared config/IAM role) is used. For MinIO/S3-compatible, set `S3_ENDPOINT` (e.g. `http://localhost:9000`).
- Local outputs/metadata go to `STORAGE_LOCAL_DIR` (default `./data`); there is no TTL/cleanup. `.env`, `data/`, `bin/`, `tmp/` are gitignored. `make clean` deletes both `bin` and `data`.
- Never commit real credentials or `.env`.

## Testing notes

- Tests that actually run ffmpeg detect it via `exec.LookPath("ffmpeg")` and skip when absent; the S3 tests use an in-process `httptest` S3 stub (no real bucket needed).
- Keep new storage behavior behind the `Storage`/`Presigner` interfaces so the API tests with fake storages keep working.
