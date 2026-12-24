# Larynx

A linguistics API server for exploring word etymology, pronunciation, and history backed by a graph database of language relationships.

## Features

- **Etymology** — Trace a word's ancestry through a Neo4j graph of `CHILD_OF` relationships (borrowed_from, derived_from, cognate_of, has_root, has_affix, etc.), with matching language family geoJSON polygons.
- **History** — Scrape [etymonline.com](https://www.etymonline.com) and use an LLM to summarize word history into a concise sentence.
- **IPA pronunciation** — Look up International Phonetic Alphabet transcriptions for English words from a SQLite database.
- **Word search** — Search English words by prefix in the Neo4j graph.
- **Blog** — Simple article CRUD stored in SQLite.
- **Caching** — Redis-backed response cache for fast repeat queries.

## Architecture

```
┌────────────┐     ┌──────────┐     ┌──────────┐
│   Client   │────▶│  Chi     │────▶│  Redis   │
└────────────┘     │  Router  │     │  (cache) │
                   │          │     └──────────┘
                   │  Handlers│────▶│  Neo4j   │
                   │          │     │  (graph) │
                   │          │────▶│  SQLite  │
                   │          │     └──────────┘
                   │          │────▶│  OpenAI  │
                   └──────────┘     │  API     │
                                    └──────────┘
```

| Component | Technology | Purpose |
|-----------|-----------|---------|
| HTTP server | Go + Chi v5 | Routing, middleware |
| Graph database | Neo4j | Etymology relationships, language geoJSON |
| Relational database | SQLite (pure Go) | Articles, IPA pronunciations |
| Caching | Redis | Response cache keyed by request URI |
| LLM | OpenAI-compatible API | History summarization |
| HTML scraping | goquery | etymonline.com parsing |

## API Endpoints

All endpoints are mounted under `/api/v1`.

### Health

| Method | Endpoint | Description |
|--------|----------|-------------|
| `GET` | `/health/` | Server version and Neo4j connectivity status |

### Words

| Method | Endpoint | Description |
|--------|----------|-------------|
| `GET` | `/words/{word}/etymology?lang=English` | Graph paths, ancestor language families, geoJSON |
| `GET` | `/words/{word}/history?lang=English` | LLM-summarized word history from etymonline |
| `GET` | `/words/{word}/ipa?lang=English` | IPA pronunciation from SQLite |
| `GET` | `/words/?prefix={prefix}` | Search English words by prefix |

### Blog

| Method | Endpoint | Description |
|--------|----------|-------------|
| `GET` | `/blog/articles` | List all articles |
| `POST` | `/blog/articles/create` | Create a new article |
| `GET` | `/blog/articles/{slug}` | Get an article by slug |
| `PATCH` | `/blog/articles/{slug}` | Update an article |
| `DELETE` | `/blog/articles/{slug}` | Delete an article |

## Authentication

There are two independent auth layers:

1. **Client bearer token** — required on **every** endpoint via the standard `Authorization` header.
2. **Admin JWT** — required *in addition to* the bearer token on blog **write** endpoints (create/update/delete), sent in the `X-Admin-JWT` header.

| Endpoint | Client bearer | Admin JWT |
|----------|:-------------:|:---------:|
| All `/health`, `/words`, `/games` endpoints | ✅ | — |
| `GET /blog/articles` and `GET /blog/articles/{slug}` | ✅ | — |
| `POST /blog/articles/create` | ✅ | ✅ |
| `PATCH /blog/articles/{slug}` | ✅ | ✅ |
| `DELETE /blog/articles/{slug}` | ✅ | ✅ |

### Client bearer token

Set `BEARER_TOKENS` in `.env` to a comma-separated list of approved tokens. Each request must include one of them:

```bash
curl -H "Authorization: Bearer <client-token>" http://localhost:8080/api/v1/blog/articles
```

### Admin JWT (blog writes)

Blog creation, editing, and deletion require a signed JWT in the `X-Admin-JWT` header. There is no login/token-issuing endpoint — the token is minted offline and used only by the site owner.

1. Set a strong secret in `.env`:
   ```
   ADMIN_JWT_SECRET=<random-secret>
   ADMIN_JWT_SUBJECT=blog-admin   # optional, defaults to blog-admin
   ```
2. Generate a token (the script reads `.env`, so the secret always matches the server):
   ```bash
   go run ./scripts/gen-admin-jwt
   ```
3. Send it alongside the client bearer token on write requests:
   ```bash
   curl -X POST http://localhost:8080/api/v1/blog/articles/create \
     -H "Authorization: Bearer <client-token>" \
     -H "X-Admin-JWT: <generated-token>" \
     -H "Content-Type: application/json" \
     -d '{"title":"Hello","description":"test","content":"body"}'
   ```

The token is an HS256 JWT signed with `ADMIN_JWT_SECRET`, carrying `sub` (the `ADMIN_JWT_SUBJECT`), `iat`, and `exp` claims. It is validated for signature, algorithm (`HS256`), expiry, and subject. A token's lifetime is set in `scripts/gen-admin-jwt/main.go` (defaults to one hour) — regenerate it when it expires.

## Swagger

API documentation is generated with [swaggo/swag](https://github.com/swaggo/swag) and served by Swagger UI. When debug mode is enabled (`DEBUG=true` in `.env`), the interactive docs are available at:

- Swagger UI: `GET /api/v1/docs`
- Raw spec: `GET /api/v1/docs/doc.json`

### Regenerating docs

Endpoints are documented via comment annotations (e.g. `@Summary`, `@Param`, `@Success`, `@Router`) directly above the handler functions. After adding or editing annotations, regenerate the `docs/` package:

```bash
# Install the CLI (binary lands in $GOPATH/bin)
go install github.com/swaggo/swag/cmd/swag@latest

# Regenerate docs from annotations
swag init -g main.go -o docs
```

The generated `docs/` directory is committed and imported via a blank import in `main.go`, so it must be regenerated whenever handlers change.

## Setup

### Prerequisites

- Go 1.26+
- Docker & Docker Compose
- OpenAI-compatible API key (for history endpoint)
- Neo4j database dump (`neo4j.dump`)

### Quick Start

```bash
# 1. Clone the repository
git clone https://github.com/jmuszka/larynx.git
cd larynx

# 2. Configure environment
cp .env.example .env
# Edit .env with your API key and database credentials

# 3. Start services
cp docker-compose.yml.example docker-compose.yml
# Edit the Neo4j volume mount path in docker-compose.yml
docker compose up -d

# 4. Restore the Neo4j database
docker compose exec neo4j neo4j-admin database restore neo4j --from-path=/data/neo4j.dump

# 5. Run
go run .
```

The server listens on the port specified in `.env` (default: `8080`).

### Running with Docker

The `larynx` service in `docker-compose.yml.example` builds a minimal Alpine image containing only the static Go binary. It reads `.env` via `env_file` and overrides the hostnames so the container reaches Neo4j and Redis over the compose network:

```bash
mkdir -p sqlite logs
sudo chown 1000:1000 sqlite logs   # the container runs as UID 1000
cp db.sqlite sqlite/               # optional: reuse an existing database
docker compose up -d --build larynx
```

| Host path  | Container path | Contents                |
|------------|----------------|-------------------------|
| `./sqlite` | `/app/data`    | SQLite database         |
| `./logs`   | `/app/logs`    | `larynx.log`            |

A `.env` file is optional: when it is absent, the required variables (`PORT`, `BEARER_TOKENS`, `ADMIN_JWT_SECRET`, `NEO4J_URI`, `NEO4J_USER`, `NEO4J_PASSWORD`, `SQLITE_PATH`) must be set in the environment or the server exits at startup.

### Running with air (recommended)

While `go run .` works, it is recommended to use [air](https://github.com/air-verse/air) for live reloading during development. Air rebuilds and restarts the server automatically whenever you edit a file.

```bash
# Install air
go install github.com/air-verse/air@latest

# Run with hot reload
air
```

### Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `8080` | HTTP server port |
| `LOG_LEVEL` | `info` | Log level: `debug`, `info`, `warn`, `error`, `fatal` |
| `LOG_FILE` | `./larynx.log` | Log file path (outputs to stdout as well) |
| `NEO4J_URI` | `neo4j://localhost:7687` | Neo4j bolt connection URI |
| `NEO4J_USER` | `neo4j` | Neo4j username |
| `NEO4J_PASSWORD` | *(required)* | Neo4j password |
| `SQLITE_PATH` | `./db.sqlite` | Path to SQLite database file |
| `REDIS_ADDR` | `localhost:6379` | Redis address (`host:port`) |
| `AI_API_KEY` | — | OpenAI-compatible API key |
| `AI_BASE_URL` | — | LLM API base URL |
| `AI_MODEL` | — | LLM model name (e.g. `deepseek-v4-flash`) |
| `BEARER_TOKENS` | — | Comma-separated list of approved client bearer tokens |
| `ADMIN_JWT_SECRET` | *(required)* | Secret used to sign/verify blog-write admin JWTs |
| `ADMIN_JWT_SUBJECT` | `blog-admin` | Expected `sub` claim on the admin JWT |

Relationship subtypes on `CHILD_OF`: `borrowed_from`, `derived_from`, `has_root`, `has_affix`, `cognate_of`.

## Caching

All word endpoints (etymology, history, IPA) check Redis before executing expensive operations. Cache keys are the request URI with query parameters sorted, plus a `:gzip` suffix for gzip-accepting clients so compressed responses are stored and served without re-encoding. Misses populate the cache with no TTL expiration.

## Project Structure

```
.
├── main.go              # Entry point
├── go.mod / go.sum      # Go module
├── Dockerfile           # Multi-stage build: static binary on Alpine
├── docker-compose.yml   # Neo4j, Redis, and Larynx containers
├── .env                 # Environment configuration
├── internal/
│   ├── ai/              # OpenAI-compatible chat client
│   ├── cache/           # Redis cache wrapper
│   ├── logging/         # Structured JSON logger (slog)
│   └── server/          # HTTP server, routing, handlers
├── scripts/
│   ├── pre-commit       # Pre-commit lint hook
│   └── gen-admin-jwt/   # Offline admin JWT generator for blog writes
└── .github/workflows/   # CI (go vet + gofmt)
```
