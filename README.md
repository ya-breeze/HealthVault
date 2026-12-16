<img src="frontend/app/icon.png" alt="HealthVault logo" width="96">

# HealthVault

HealthVault is a personal health-tracking application. Its food-logging capability uses AI to recognize a photographed meal and track its nutrition over time.

## Repository map

- [`backend/`](backend/) — Go backend
- [`frontend/`](frontend/) — Next.js application
- [`e2e/`](e2e/) — Playwright end-to-end tests

For project vocabulary and behavior, see [`CONTEXT.md`](CONTEXT.md). Architectural decisions are documented in [`docs/adr/`](docs/adr/).

Run `make lint` and `make test` before opening a PR. `make lint` includes
`make security`: pinned Go vulnerability/source scans and production npm audits.
The security gate needs network access and Go 1.26.12 or newer (automatic toolchain
selection is supported). See [security validation](docs/security-gate.md) for
findings, limitations and timing. There is no scheduled security scan.
