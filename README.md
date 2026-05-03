# imgsrv

`imgsrv` is a disk image artifact server for publishing versioned image formats
and materializing them for consumers such as Incus. It is intended to accept
authenticated image uploads, record immutable release versions and image
variants, store downloadable image formats in a content-addressed store, expose
direct download APIs, and optionally expose metadata that Incus can consume as a
remote image source.

Status: early implementation. The service entrypoint, HTTP API scaffold,
durable upload intake, SQLite schema, pluggable CAS storage, and direct CAS
blob serving exist; publication worker logic has not landed yet. The current
product direction is captured in the [architecture docs](docs/docs/architecture/index.md).

## Repository Layout

- [DESIGN.md](DESIGN.md) — historical design draft for the initial service shape.
- [cmd/imgsrv](cmd/imgsrv) — Go service entrypoint.
- [internal/cli](internal/cli) — Cobra/Viper command wiring.
- [internal/httpapi](internal/httpapi) — HTTP API adapter.
- [docs/](docs/) — Docusaurus source for <https://imgsrv.meigma.dev>.
- [scripts/configure_github_repo.py](scripts/configure_github_repo.py) —
  helper for applying [.github/repository-settings.toml](.github/repository-settings.toml).
- [.github/workflows/ci.yml](.github/workflows/ci.yml) — CI entry point.

## Local Development

Prerequisites:

- Go `1.26.2`.
- Node.js `22.22.2`, matching [.nvmrc](.nvmrc).
- `npm`.
- Moon, for repository-level task orchestration.

Run the Go checks:

```sh
go test ./...
go build -o bin/imgsrv ./cmd/imgsrv
```

Run tagged integration tests, including catalog store provider coverage and the
Testcontainers-backed end-to-end upload harness:

```sh
moon run root:test-integration
```

Run the scaffolded API locally:

```sh
go run ./cmd/imgsrv start
```

The server stores local development state under `.imgsrv/` by default. Startup
creates `.imgsrv/state/imgsrv.db` after applying embedded database migrations
and prepares local upload scratch, working, and CAS directories. By default,
CAS uses imgsrv's local filesystem adapter under that directory so local
promotion remains durable and direct serving can return files through the
kernel fast path. Use `--data-dir` or `IMGSRV_DATA_DIR` to place service state,
local upload scratch, working files, and default CAS data elsewhere. Use
`--cas-blob-url` or `IMGSRV_CAS_BLOB_URL` to opt into a Go CDK blob bucket.
S3-compatible storage is not documented as supported until a driver and
integration tests are added. Explicit `file://` blob URLs use Go CDK `fileblob`
behavior and are not the hardened default local adapter.

`POST /api/images` currently initializes durable resumable upload intake. It
accepts JSON publication metadata, records an `uploading` upload session, and
returns the session ID plus the tus creation URL and required tus metadata
header value. Clients then upload qcow2 bytes through `/api/uploads/tus/`.
When tusd reports completion, imgsrv claims the local tus file into job-owned
working storage, records a queued publication job plus accepted source artifact,
and exposes the job URL through `GET /api/uploads/{upload_session_id}`. It does
not authenticate requests yet, run a worker, promote bytes into CAS, or publish
catalog-visible image records. Use `--max-upload-bytes` or
`IMGSRV_MAX_UPLOAD_BYTES` to enforce an optional qcow2 upload size cap; the
default `0` leaves the app-level cap disabled.

SQLite remains the default catalog store for now. PostgreSQL is available as the
target durable catalog provider with
`--catalog-store postgres --postgres-url postgres://...`; `IMGSRV_POSTGRES_URL`
can also provide the connection URL. Experimental rqlite catalog storage remains
available with `--catalog-store rqlite --rqlite-url http://127.0.0.1:4001`;
rqlite nodes must be started with foreign keys enabled.

The current service can serve sharded immutable CAS blob paths:

```text
/cas/sha256/{first-two-hex}/{64-char-sha256}
```

The direct CAS handler is an implementation path behind the service. User-facing
downloads should go through semantic API download routes so `imgsrv` remains the
policy boundary for visibility, authentication, redirects, and backend behavior.

Server logging defaults to plaintext `slog` records at `info` verbosity. Use
`--log-format json` or `IMGSRV_LOG_FORMAT=json` for JSON logs, and use
`--verbosity debug|info|warn|error` or `IMGSRV_VERBOSITY` to control the minimum
log level.

OpenTelemetry HTTP metrics are exposed on a separate Prometheus scrape listener
at `127.0.0.1:9464/metrics` by default. Use `--metrics-listen` or
`IMGSRV_METRICS_LISTEN` to change the listener address, `--metrics-path` or
`IMGSRV_METRICS_PATH` to change the path, and `--metrics-listen ''` to disable
the metrics listener. Application packages should receive the configured
telemetry providers and create package-scoped meters through `Telemetry.Meter`.

Install and run the documentation site locally:

```sh
cd docs
npm ci
npm run start
```

Build the documentation site:

```sh
cd docs
npm run build
```

Run the repository CI contract locally:

```sh
moon ci --summary minimal
```

## Documentation

- Project docs: <https://imgsrv.meigma.dev>
- Repository: <https://github.com/meigma/imgsrv>
- Architecture docs: [docs/docs/architecture](docs/docs/architecture/index.md)
- Historical design draft: [DESIGN.md](DESIGN.md)

## Support

Use [GitHub Discussions](https://github.com/meigma/imgsrv/discussions) for
questions and general discussion. Use
[GitHub Issues](https://github.com/meigma/imgsrv/issues) for non-security bug
reports and feature requests.

Do not report vulnerabilities in public channels. See [SECURITY.md](SECURITY.md).

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for contribution guidelines, local setup
expectations, and pull request workflow.

## Security

See [SECURITY.md](SECURITY.md) for supported versions and the private
vulnerability reporting path.

## License

`imgsrv` is licensed under either of:

- [Apache License, Version 2.0](LICENSE-APACHE)
- [MIT License](LICENSE-MIT)

at your option.
