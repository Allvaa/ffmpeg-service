# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/ffmpeg-service ./cmd/server

FROM alpine:3.22
RUN apk add --no-cache ffmpeg ca-certificates tzdata tini \
	&& addgroup -S app \
	&& adduser -S -G app -h /app app \
	&& mkdir -p /data /tmp/ffmpeg-service \
	&& chown -R app:app /data /tmp/ffmpeg-service

COPY --from=build /out/ffmpeg-service /usr/local/bin/ffmpeg-service

WORKDIR /app
USER app
ENV HOME=/tmp \
	ADDR=:8080 \
	STORAGE_LOCAL_DIR=/data \
	TEMP_ROOT=/tmp/ffmpeg-service
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
	CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/sbin/tini", "--", "ffmpeg-service"]
