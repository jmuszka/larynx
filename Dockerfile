# Build stage: compile a static, stripped binary.
FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/larynx .

# Runtime stage: Alpine plus the binary. Alpine already ships the CA bundle
# needed for outbound HTTPS (etymonline, AI API).
FROM alpine:3.25

RUN mkdir -p /app/data /app/logs && chown -R 1000:1000 /app
WORKDIR /app

COPY --from=build /out/larynx /usr/local/bin/larynx

USER 1000:1000

ENV SQLITE_PATH=/app/data/db.sqlite \
    LOG_FILE=/app/logs/larynx.log

VOLUME ["/app/data", "/app/logs"]
EXPOSE 8080

ENTRYPOINT ["larynx"]
