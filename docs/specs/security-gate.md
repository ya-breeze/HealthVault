# HealthVault security validation gate (Idea 344)

## Goal and scope

Run known-vulnerability and Go source scanning as part of the existing validation
entry point. Keep the SQLite FTS5 build configuration consistent. Fix reachable
findings and record any accepted findings individually. This is a source and
dependency gate, not an authentication audit or container/Android scanner.

## Validation commands

```sh
make security
make test-security
make lint
make test
make test-workflows
```

The required post-publication E2E declaration remains
`.idea-forge/validation.json`: run the full HealthVault synthetic profile on the
exact published PR head and retain source, execution, report and cleanup proof.
Android sources are unchanged; local `make test`/`make lint` explicitly skip Android
without its SDK, and must not be described as an Android validation result.

## Implementation contract

- `make security` runs pinned govulncheck and gosec over `backend/` with
  `sqlite_fts5`, followed by `npm audit --omit=dev` in `frontend/` and `e2e/`.
- `make lint` requires `security`; the IdeaForge-discovered validation manifest
  already requires `make lint` and `make test`. This wires scanning into future
  implementation validation. `make all` remains build-only.
- Any advisory severity in the production npm graph fails. Development-only
  packages are omitted by dependency scope, not an advisory severity threshold.
  E2E currently contains only devDependencies, so its production audit is empty.
- Tool downloads are pinned, build-cached by Go, and isolated from the application's
  dependency graph. Advisories come from current network databases on each run;
  network/tool/load failures fail the gate. Offline success is not promised.
- No new CI or schedule is added. The existing Forgejo workflow deploys `main`
  through the trusted VM runner; it is not a scheduled security scan. Do not add
  arbitrary repository commands to that deployment runner.
- No rule-wide gosec exclusions. Local suppressions require a specific rule and
  a reason at the affected statement. Keep an auditable findings ledger.

## Ownership and rollout

The repository owner and implementing agent resolve scan failures before PR
handoff. Review suppressions on every affected-code change and scanner bump.
Update pinned scanner versions in reviewed PRs, rerun the complete gate and review
new findings rather than silently updating tools. Current databases can make a
previously green revision fail later.

Merging `main` automatically deploys the VM through the existing workflow. This PR
requires owner approval for the merge and that deployment; the pilot performs no
separate production deployment. See `../security-gate.md` for first-run resolutions and rollout ranking.
