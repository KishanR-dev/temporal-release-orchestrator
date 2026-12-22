FROM golang:1.23-alpine AS builder
WORKDIR /app

COPY go.mod go.sum* ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o /bin/orchestrator ./cmd/server

FROM alpine:3.21
RUN adduser -D -u 10001 appuser && apk add --no-cache ca-certificates
USER appuser
WORKDIR /home/appuser
COPY --from=builder /bin/orchestrator /usr/local/bin/orchestrator

EXPOSE 8080
ENTRYPOINT ["orchestrator"]
