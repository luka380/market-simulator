.PHONY: build run tidy docker-up docker-down docker-logs clean test download-data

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

download-data:
	mkdir -p data
	curl -L -o data/ISO10383_MIC.csv "https://www.iso20022.org/sites/default/files/ISO10383_MIC/ISO10383_MIC.csv"
