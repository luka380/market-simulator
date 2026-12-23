FROM golang:1.27.5-alpine3.25 AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o bin/market-simulator ./cmd

FROM alpine:3.25.1
RUN apk add --no-cache ca-certificates tzdata
WORKDIR /app
COPY --from=builder /app/bin/market-simulator .
RUN mkdir -p data
COPY --from=builder /app/data ./data
EXPOSE 8080
ENV GIN_MODE=release
USER nobody
CMD ["./market-simulator"]
