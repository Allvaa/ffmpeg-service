APP := ffmpeg-service
BIN := bin/$(APP)

.PHONY: build run test fmt vet tidy docker-build up down clean

build:
	CGO_ENABLED=0 go build -trimpath -o $(BIN) ./cmd/server

run:
	go run ./cmd/server

test:
	go test ./...

fmt:
	gofmt -w .

vet:
	go vet ./...

tidy:
	go mod tidy

docker-build:
	docker build -t $(APP):latest .

up:
	docker compose up -d --build

down:
	docker compose down

clean:
	rm -rf bin data
