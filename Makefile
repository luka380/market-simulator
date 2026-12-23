.PHONY: env build run tidy docker-up docker-down docker-logs clean test download-data

# Creates .env from .env.example with random secrets; never overwrites one
env:
	@test ! -e .env || { echo ".env already exists, not changed"; exit 1; }
	@umask 077; while IFS= read -r line; do case "$$line" in \
		DB_PASSWORD=|INFLUX_TOKEN=|ADMIN_API_KEY=|INFLUX_ADMIN_PASSWORD=) echo "$$line$$(openssl rand -hex 32)";; \
		*) echo "$$line";; esac; done < .env.example > .env
	@echo "created .env with random secrets"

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
	go test -race ./...

download-data:
	mkdir -p data
	curl -L -o data/ISO10383_MIC.csv "https://www.iso20022.org/sites/default/files/ISO10383_MIC/ISO10383_MIC.csv"
