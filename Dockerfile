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

# Text-to-speech: install espeak-ng, then keep only the dictionaries needed by
# the voices in internal/speech/voices.tsv (the single source of truth) and
# check that every listed voice really speaks. This is one layer so the deleted
# dictionaries never reach the image. espeak-ng exits 0 even when a dictionary
# is missing, so any stderr output or a non-RIFF/WAVE result fails the build.
# The Latin test word also exercises the en_dict fallback that non-Latin
# voices use for Latin text.
COPY internal/speech/voices.tsv /tmp/voices.tsv
RUN set -eu; \
    apk add --no-cache espeak-ng; \
    data=/usr/share/espeak-ng-data; \
    tail -n +2 /tmp/voices.tsv | cut -f3 | sort -u > /tmp/dicts; \
    for f in "$data"/*_dict; do \
        grep -qxF "$(basename "$f" _dict)" /tmp/dicts || rm -f "$f"; \
    done; \
    tail -n +2 /tmp/voices.tsv | while IFS="$(printf '\t')" read -r lang voice dict; do \
        if ! printf 'test' | espeak-ng -v "$voice" --stdout > /tmp/out.wav 2> /tmp/err \
            || [ -s /tmp/err ] \
            || [ "$(head -c 4 /tmp/out.wav)" != RIFF ] \
            || [ "$(head -c 12 /tmp/out.wav | tail -c 4)" != WAVE ]; then \
            echo "espeak-ng voice $voice ($lang, ${dict}_dict) failed:" >&2; \
            cat /tmp/err >&2; \
            exit 1; \
        fi; \
    done; \
    rm -f /tmp/voices.tsv /tmp/dicts /tmp/out.wav /tmp/err

RUN mkdir -p /app/data /app/logs && chown -R 1000:1000 /app
WORKDIR /app

COPY --from=build /out/larynx /usr/local/bin/larynx

USER 1000:1000

ENV SQLITE_PATH=/app/data/db.sqlite \
    LOG_FILE=/app/logs/larynx.log

VOLUME ["/app/data", "/app/logs"]
EXPOSE 8080

ENTRYPOINT ["larynx"]
