.PHONY: build run tidy docker-up docker-down docker-logs clean test

build:
	go build -o bin/market-simulator ./cmd

run: build
	./bin/market-simulator

tidy:
	go mod tidy

docker-up:
	docker compose up -d --build

docker-down:
	docker compose down

docker-logs:
	docker compose logs -f

clean:
	rm -rf bin/

test:
	go test ./... -v
