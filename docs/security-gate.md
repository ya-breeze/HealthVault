# Security gate: first run and rollout

Pilot date: 2026-11-11. Rechecked on current `main`: 2026-12-16. Owning Idea: [344](https://ideaforge.ikoro.in/idea/344).

## Running and interpreting the gate

`make security` runs govulncheck v1.9.0, gosec v2.30.0 (both with `sqlite_fts5`),
and `npm audit --omit=dev` in frontend and E2E. `make lint` requires it;
`make all` remains build-only. See [the implementation contract](specs/security-gate.md).

This is validation wiring, not a new CI schedule. The existing canonical Forgejo
workflow is main-only VM deployment. No unattended periodic vulnerability alerting
was added. Run `make lint` before every PR; an unchanged lockfile can become unsafe
as advisory databases change. The owner should schedule canonical CI as a separate
follow-up before enabling dependency-update PR automation.

Go 1.26.12 or newer is required by `backend/go.mod`; default Go toolchain selection
downloads a suitable toolchain automatically. Do not set `GOVERSION` to disguise
an older compiler from govulncheck. Local checks attest the selected compiler,
not the compiler or libraries in an already deployed binary. The release binary uses
the compiler in `backend/Dockerfile`. The official image disables automatic toolchain
selection, so a builder older than `go.mod` fails the build. Update the pinned image
and the `go` directive together.

## Initial dependency findings and resolution

| Finding | First-run version | Resolution |
| --- | --- | --- |
| GO-2026-6859 (`net/http`) | Go 1.26.9 | Minimum Go raised to 1.26.11 |
| GO-2026-6809 (`crypto/x509`) | Go 1.26.9 | Minimum Go raised to 1.26.11 |
| GO-2026-5771, GO-2026-4773, GO-2026-4770, GO-2026-4569 | MCP SDK 1.3.0 | SDK 1.4.1 and its required oauth2/segmentio dependencies |

## Recheck on 2026-12-16

`main` already had the MCP SDK update above (PR 13), plus x/crypto 0.59.0. This branch
raised the minimum Go version. The rerun with Go 1.26.11 found five new reachable
standard-library advisories: GO-2026-7052, GO-2026-7051, GO-2026-7049 and GO-2026-7037 (`net/http`), and
GO-2026-7039 (`mime/multipart`). Go 1.26.12 fixes all five. The minimum Go version
and the builder image were raised to it. The gate then passed with no findings.

## Initial npm findings

Frontend audit initially reported five affected production packages (one critical,
three high, one moderate). All were upgraded, with no production npm exceptions:
Next.js 16.2.9 to 16.4.6, and compatible lockfile updates for its transitive
PostCSS/sharp dependencies, baseline-browser-mapping and source-map-js.

Complete initial npm advisory identifiers (all resolved by those updates):

- **baseline-browser-mapping**: GHSA-w5vr-8v7q-w6rv.
- **next**: GHSA-6gpp-xcg3-4w24, GHSA-m99w-x7hq-7vfj, GHSA-89xv-2m56-2m9x, GHSA-68g3-v927-f742, GHSA-4633-3j49-mh5q, GHSA-4c39-4ccg-62r3, GHSA-p9j2-gv94-2wf4, GHSA-q8wf-6r8g-63ch, GHSA-955p-x3mx-jcvp, GHSA-p293-qw3h-jr36, GHSA-2xp9-vwfh-vxw4, GHSA-vcvr-r3jv-pc5j, GHSA-4jqv-mc3x-m676, GHSA-39w2-rjm5-chcv, GHSA-f87g-xv8r-7p7x, GHSA-mcj8-r9mp-w47p, GHSA-cjq9-62q9-8jv4, GHSA-2464-fhr4-w9xw, GHSA-p3m5-59mp-jv5r, GHSA-673q-mjm6-r5xr.
- **postcss**: GHSA-qx2v-qp2m-jg93, GHSA-6g55-p6wh-862q, GHSA-fxqj-rqcc-2cmp, GHSA-r28c-9q8g-f849.
- **sharp**: GHSA-f88m-g3jw-g9cj, GHSA-rgj7-g3m4-5g8c, GHSA-wq5f-xc86-pv6w.
- **source-map-js**: GHSA-68fv-2mgg-jv7q.

The E2E production audit reported zero findings. All its packages are development
dependencies, so this deliberately does not scan Playwright/TypeScript. Dev-only
advisories are outside this production gate, not individually accepted runtime risks.
Full audits remain useful when upgrading build/test tooling. `npm audit fix` hit
an npm 10 resolver error; explicit compatible updates were used instead. No forced
or major-version remediation was applied.

## Ranked rollout after this pilot

Read-only inventory checked 2026-11-11; no scans or changes were performed in these
repositories. The original eleven-repository count is historical; the current
mirror catalog contains 22. This ranking covers the relevant original applications
and the shared authentication library, not blanket authorization for all projects.

| Rank | Repository | Next gate and reason |
| --- | --- | --- |
| 1 | kin-core | Shared auth: Go scanners and unit-test CI; verify each consumer update independently |
| 2 | KinCart | Real family data and AI actions: Go + production npm; add PR checks beside main-only deployment |
| 3 | Diary | Sensitive journal: Go + next-frontend production audit + synthetic E2E; establish CI |
| 4 | GeekBudgetBE | Financial/import data: Go + active frontend audit; establish CI; existing Dependabot covers devcontainers only |
| 5 | email-parser | Private mail/credentials: Go scans in make check, fixture/race/backup tests in CI |
| 6 | whatsapp-relay | Production npm + offline Node tests; preserve real-account dry-run boundary |
| 7 | immich-feeder | Writes shared photo library: Go scans + mocked tests in CI |
| 8 | idea-forge | Automation control plane: Go Store + npm; choose Python scanning separately, preserve isolated tests |
| 9 | portfolio-analysis | Scan both Go modules + frontend npm; establish canonical PR test checks beyond legacy GitHub build |
| 10 | health-connect-webhook | Android/Gradle dependency scanning plus tests/build/lint; Go/npm recipe does not apply |

All are now Forgejo-primary. Only HealthVault and KinCart have visible canonical
Forgejo workflows, both main-only delivery. Legacy GitHub workflow files in
portfolio-analysis and health-connect-webhook do not establish canonical PR checks.
The other seven listed repositories have no workflow files. Do CI first, then
scheduled scanning, then a Forgejo-compatible updater. Dependabot on GitHub mirrors
would open PRs on the wrong forge. Validate updater support before enabling it.

kin-core rollout must account for consumer-specific vendoring: Diary and KinCart
replace it with local third_party copies; HealthVault and GeekBudgetBE still refer
to v0.1.0. A library release alone does not update those consumers.

## Go source findings and individual decisions

The first gosec run found 89 findings in 108 source files (22,938 lines), with no
package-load errors. [The complete ledger](security-gosec-baseline.json) identifies
every original rule, path, line, decision and reason. This ledger is documentation,
not a scanner ignore file. The applicable statement has a rule-specific `#nosec`
reason, so a new finding elsewhere still fails.

Concrete changes: set a 10-second HTTP header-read timeout; cap expanded Health
Connect ZIP databases at 512MiB (header check plus streaming limit); propagate
successful temporary-file and USDA/OFF prepared-statement close failures; log
incomplete photo responses; create new generated MCP configs with 0600 permissions. The ZIP regression test covers
the exact limit, oversize and a forged uncompressed-size header, and verifies
cleanup. Existing archive-format and runtime boundaries remain covered by their
repository suites.

Accepted findings include fixed SQL syntax fragments with bound search inputs,
validated/generated backup and photo paths, intentional durable backup jobs, 0700
private directories, trusted-runtime-group photo reads, and best-effort
cleanup/response writes. Logout keeps its earlier best-effort writes. If the
blacklist write fails, logout still succeeds and the access token stays valid for
up to 15 minutes. Idea 181 covers a different accepted risk: refresh tokens
survive a browser logout. This gate does not fix session revocation. These are
explicit residual-risk decisions for owner review, not proof that all operations
are infallible.

The first run also reported three module-only advisories in x/crypto 0.55.0:
GO-2026-6355, GO-2026-6354 and GO-2026-5932. No affected package was imported.
The 2026-12-16 scan with x/crypto 0.59.0 no longer reports them, so no govulncheck
finding is accepted. No govulncheck suppression is used.

## Measured runtime

On 2026-12-16 a complete warm run took **6.9 seconds**; the run that also compiled
the tools for a new Go version took 3 minutes 42 seconds.

A complete successful `make security` took **10.64 seconds** with warm Go/tool
build caches and installed npm dependencies on 2026-11-11, restricted to CPUs 1-3.
It still queried the current advisory databases. First use downloads scanners and
possibly the Go toolchain and compiles SQLite; cold preparation took several
minutes during this pilot and was not timed as a single isolated gate. Network
latency and future scanner rules can change both numbers. Keep it separate from
`make all` for interactive builds; it remains mandatory in `make lint` for PRs.
