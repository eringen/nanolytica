# Changelog

## v0.2.0 — 2026-12-04

- Bring the Cloud dashboard and applicable analytics features to the SQLite self-hosted edition.
- Add teams, invitations, read-only access, combined views, public dashboards, events, goals, journeys, funnels, retention, and sessions.
- Add local AI reports/chat and PDF export, with optional browser model downloads.
- Upgrade talkDOM and ECharts, preserve UI state during WebSocket updates, add activity heatmaps and dynamic chart detail, and improve responsive layouts.
- Upgrade tracking with engagement snapshots, Web Vitals, native events, automatic link/download/404 events, and resilient collection transport.
- Import legacy per-site databases read-only, retain existing tracker aliases, and add configurable SQLite retention.
- Package embedded executables for Linux, macOS, and Windows; add non-root Docker builds and GitHub Actions checks/releases.

See the README upgrade instructions before replacing an existing installation. Analytics now use `analytics.sqlite`; accounts/settings use `users.sqlite`. Set retention to `0` before migrating if all historical data must be retained.

## v0.1.0

Initial standalone self-hosted analytics release.
