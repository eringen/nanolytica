# Nanolytica

Self-hosted analytics for websites and native apps, powered entirely by SQLite. The dashboard, tracker, fonts, charts, and local AI runtime ship in one executable. No external database service is required.

## Features

- Multiple sites, combined views, teams, invitations, and read-only access.
- Responsive ECharts dashboards with up to 100 time intervals, finer data on zoom, comparisons, and timezone-aware activity heatmaps.
- WebSocket updates that preserve open panels, filters, chart instances, and zoom selections.
- Page, campaign, referrer, location, browser, OS, screen-size, and device breakdowns.
- Visitor journeys, funnels, retention cohorts, sessions, custom events, goals, and event values.
- Engagement, scroll depth, Core Web Vitals, bot analytics, and optional outbound-link/download/404 tracking.
- Public dashboards, CSV exports, local AI reports and chat, and PDF reports.
- Cookie-free collection with DNT support, bounded ingestion queues, per-site rate limits, and configurable retention.
- Automatic import of earlier self-hosted databases without modifying the original files.

AI inference runs in the browser. Model weights download separately when you choose a model; they are not bundled in the executable. The app does not install a tracker on its own pages. Collection and dashboard authentication have different storage requirements: the dashboard uses session cookies and saves display preferences.

## Run a release

Download your platform archive from [GitHub Releases](https://github.com/eringen/nanolytica/releases), verify it against the release's `SHA256SUMS`, and extract it. Available targets are Linux amd64/arm64, macOS amd64/arm64, and Windows amd64.

On macOS/Linux:

```sh
export NANOLYTICA_USERNAME=admin
export NANOLYTICA_PASSWORD='replace-with-a-long-password'
export SESSION_SECRET="$(openssl rand -hex 32)"
./nanolytica
```

Open `http://localhost:8080/dashboard/` and sign in. Keep the same session secret across restarts. The binary reads environment variables; it does **not** automatically load `.env`. The included `.env.example` documents the settings. On Windows, configure the equivalent environment variables before running `nanolytica.exe`.

Without a password on first startup, a random administrator password is printed once. The administrator username is established on first startup. Setting `NANOLYTICA_PASSWORD` on later starts resets that account's password. No SMTP is needed for this account.

Create a site and copy its Setup snippet:

```html
<script defer src="https://analytics.example.com/nanolytica.js" data-site-id="YOUR-SITE-UUID"></script>
```

Use your installation's actual HTTPS address. The tracker intentionally skips localhost and automated browsers; the collector API can be used directly for local verification. Integration instructions and native API examples are available at `/documents` and in the dashboard Docs tab.

## Docker

```sh
cp .env.example .env
# Edit .env: choose a password and set SESSION_SECRET from `openssl rand -hex 32`.
docker compose up -d --build
```

Compose uses a persistent named volume for `/app/data`. The image runs as UID/GID 10001. If you replace the named volume with a bind mount, make that directory writable by this user. Back up the volume before replacing an existing installation.

For HTTPS deployment, set `BASE_URL=https://analytics.example.com`, `COOKIE_SECURE=true`, and `SESSION_SECRET`. Forward WebSocket upgrades through your reverse proxy. Set `NANOLYTICA_TRUSTED_PROXIES` to the proxy's actual peer CIDRs so client IP hashing and optional GeoIP use the right address.

`GET /health` reports database and ingestion status; `./nanolytica -health` is the built-in probe. The Dockerfile includes a health check. GitHub Actions builds and tests the image; it does not publish a container registry image.

## Upgrade an existing installation

1. Stop the old process and back up the complete data directory, including any SQLite WAL files. Do not run the old and new collectors against the same installation during migration.
2. Keep `NANOLYTICA_DB_PATH` pointing to the old main database (default `data/nanolytica.db`). Keep other site's `.db` files beside it. Start the new executable with your existing administrator credentials and a session secret.
3. Startup opens legacy files read-only, imports visits, bots, site names, and hashing salts, and records each completed import transaction. Repeated starts do not duplicate the imported history or restore deliberately deleted sites. Allow enough disk space for both the original files and the new database.
4. Verify the imported sites and counts. `/admin/analytics/` redirects to the new dashboard. Existing `/api/analytics/collect` requests and tracker `data-site` names continue to work through imported aliases. Newly created sites use UUID snippets from Setup.

The new application writes analytics to `analytics.sqlite` and accounts/settings to `users.sqlite`, beside the legacy main database by default. Do not point those destinations at a legacy file. Old per-site files remain available for rollback; events received after upgrading are only in the new analytics database. A newly added legacy file is imported on the next startup, but completed sources are not imported again.

Retention defaults to 365 days, including imported records. Set `NANOLYTICA_RETENTION_DAYS=0` **before first startup** if you need to preserve all historical analytics. Backups and the untouched legacy files have their own retention lifecycle.

## Configuration

| Variable | Default | Purpose |
| --- | --- | --- |
| `PORT` | `8080` | HTTP port |
| `BASE_URL` | `http://localhost:8080` | Public origin used in links and email |
| `NANOLYTICA_USERNAME` | `admin` | Initial administrator login |
| `NANOLYTICA_PASSWORD` | Generated initially | Administrator password |
| `SESSION_SECRET` | Random on localhost | At least 32 bytes encoded as hex; required for non-local origins |
| `NANOLYTICA_DB_PATH` | `data/nanolytica.db` | Legacy import source and default data directory |
| `NANOLYTICA_ANALYTICS_DB` | `analytics.sqlite` beside legacy source | New analytics database |
| `NANOLYTICA_USER_DB` | `users.sqlite` beside legacy source | Accounts, teams, site settings, sessions, and import aliases |
| `NANOLYTICA_RETENTION_DAYS` | `365` | Analytics expiry; `0` disables cleanup |
| `COOKIE_SECURE` | Derived from `BASE_URL` | Use `true` behind HTTPS; example/Compose explicitly default to `false` |
| `NANOLYTICA_TRUSTED_PROXIES` | Empty | Comma-separated trusted proxy CIDRs |
| `NANOLYTICA_CORS_ORIGINS` | `*` | Permitted collection origins |
| `GEOIP_DB` | Empty | Optional path to a local MaxMind database |
| `NANOLYTICA_MAX_SITE_EVENTS_PER_MIN` | `1000` | Collection limit per site |
| `NANOLYTICA_STATS_CACHE_TTL_SEC` | `60` | Dashboard query cache TTL |
| `SMTP_HOST`, `SMTP_PORT` | Empty, `587` | Optional email server |
| `SMTP_USERNAME`, `SMTP_PASSWORD`, `SMTP_FROM` | See `.env.example` | Optional SMTP credentials/sender |

SMTP enables additional verified registrations and team invitations. Configure your email provider and `BASE_URL` before using these features. Keep database files on local persistent storage; SQLite WAL files should not be shared across machines. The default `NANOLYTICA_MODE=all` runs collection and the dashboard together.

Expiry runs at startup and hourly in short batches. Deleted records free pages for SQLite to reuse; they do not immediately shrink the database file. For consistent backups, stop the process and copy both current databases and their sidecars, or use SQLite's online backup API. Restore analytics and account databases together so site UUIDs and salts match.

## Build and test

Use Go 1.24 or newer, Node 24.15 or newer, npm, and Make. Python 3 is needed for release archives. Dependencies and the templ generator are pinned by the repository.

```sh
npm ci
make singlebinary
./nanolytica
```

`make build` builds a development executable that serves assets from `static/`. `make singlebinary` embeds those assets and can run outside the repository.

```sh
make templ assets
go vet ./...
go test -race ./... -timeout=180s
npm run test:reports
npx playwright install chromium
npm run test:browser
```

The Go suite exercises real temporary SQLite databases, imports, queries, permissions, and ingestion. Browser tests cover responsive layouts, tracker delivery, teams, charts, and an embedded executable with real collection and WebSockets. They use isolated temporary data, not your installation.

To package a target after generating assets:

```sh
GOOS=linux GOARCH=arm64 VERSION=v0.2.0 python3 scripts/package-release.py
```

Archives and SHA-256 sidecars are written to `dist/`. `make release` packages the host target. `make build-linux`, `make build-darwin`, and `make build-windows` provide common presets.

## GitHub builds and releases

`.github/workflows/build.yml` runs on pull requests, main pushes, tags, and manual dispatch. It generates assets, runs Go vet/race tests, runs the report and Chromium suites, cross-compiles five embedded binaries with CGO disabled, starts the packaged releases on Linux, macOS, and Windows, and smoke-tests Docker. Branch runs retain downloadable build artifacts.

Push a new `v*` tag after committing changes to publish a GitHub Release. Publication waits for all checks, binaries, and the container test. The release includes platform archives and `SHA256SUMS`; no additional release secret is needed beyond the workflow's scoped GitHub token.

## Project layout

- Root Go files: HTTP handlers, authentication, teams, analytics queries, ingestion, import, and retention.
- `internal/sqlitedb/`: SQLite connections, schema, calendar functions, and aggregates.
- `templates/`: server-rendered templ components.
- `fe_src/`: TypeScript, ECharts rendering, tracker, local report runtime, and theme styles.
- `tests/`: report and browser tests/fixtures.
- `scripts/`: asset builds and release packaging.

See [CHANGELOG.md](CHANGELOG.md) for release changes. Licensed under the [MIT License](LICENSE).
