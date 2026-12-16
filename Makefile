ROOT_DIR := $(dir $(realpath $(lastword $(MAKEFILE_LIST))))

# SQLite FTS5 is a compile-time option in mattn/go-sqlite3. Without this tag,
# "CREATE VIRTUAL TABLE ... USING fts5" fails at runtime with "no such module: fts5",
# which the USDA food index depends on. Keep it on build, test and vet alike.
GO_TAGS := sqlite_fts5

.PHONY: all build test test-backend test-frontend test-android test-e2e test-e2e-disposable test-workflows lint lint-android lint-e2e run-backend android-apk

DISPOSABLE_OWNER ?=

all: build

build:
	@cd $(ROOT_DIR)/backend/cmd && go build -tags $(GO_TAGS) -o ../bin/hcw .

# `test` runs every suite. The frontend's Vitest suite covers the weight-chart
# pure functions (projection, crossing, horizon, BMI, band conversion) whose
# edge cases are impractical to reach through Playwright; leaving it out of
# `make test` meant nothing ever ran it.
test: test-security test-backend test-frontend test-android

test-backend:
	@cd $(ROOT_DIR)/backend && go test -tags $(GO_TAGS) ./...

test-frontend:
	@cd $(ROOT_DIR)/frontend && npm test --silent

# Requires Python 3 and PyYAML. This reads workflow files without starting jobs.
test-workflows:
	@cd $(ROOT_DIR) && python3 -m unittest discover -s tests/workflows -p 'test_*.py'

# android/README.md has the SDK setup this needs. Both android/local.properties
# and $ANDROID_HOME are absent in this environment, so this prints a visible
# skip notice rather than failing — `make test` stays green, but green here
# proves nothing about android/; see docs/adr/ADR-014.
test-android:
	@if [ -z "$$ANDROID_HOME" ] && [ ! -f "$(ROOT_DIR)android/local.properties" ]; then \
		echo "SKIP test-android: no Android SDK found (ANDROID_HOME unset, android/local.properties absent)"; \
	else \
		cd $(ROOT_DIR)android && ./gradlew testDebugUnitTest; \
	fi

# E2E_ARGS forwards flags to Playwright — `make test-e2e E2E_ARGS=--retries=0`
# is how a stability gate asks for first-attempt results. Without it the
# config's `retries: 1` applies silently, and a run that failed once and passed
# on retry reports as "1 flaky" rather than as the failure it is.
test-e2e: $(ROOT_DIR)e2e/node_modules/.install-stamp
	@cd $(ROOT_DIR)e2e && BASE_URL=$(or $(BASE_URL),http://192.168.1.54:8892) npx playwright test --reporter=line $(E2E_ARGS)

# Run the full suite in a private, synthetic stack through the e2e_lite runner.
# The runner supplies BASE_URL inside the stack, keeps results and removes its
# labeled resources afterwards, without using WIP.
test-e2e-disposable:
	cd /data/Useful/ai/truenas && python3 -m e2e_lite.runner --checkout "$(ROOT_DIR)" \
		--profile healthvault --suite full --owner "$(or $(DISPOSABLE_OWNER),healthvault-e2e)"

$(ROOT_DIR)e2e/node_modules/.install-stamp: $(ROOT_DIR)e2e/package-lock.json
	@cd $(ROOT_DIR)e2e && npm ci
	@touch $(ROOT_DIR)e2e/node_modules/.install-stamp

lint: security lint-android lint-e2e
	@cd $(ROOT_DIR)/backend && go vet -tags $(GO_TAGS) ./...

# Pinned tools run outside the application module graph. Go caches builds and
# downloads; every invocation still fetches current vulnerability advisories.
GOVULNCHECK_VERSION := v1.9.0
GOSEC_VERSION := v2.30.0
.PHONY: security security-go security-npm test-security
security: security-go security-npm

security-go:
	@cd $(ROOT_DIR)backend && go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) -tags $(GO_TAGS) ./...
	@cd $(ROOT_DIR)backend && go run github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION) -tags $(GO_TAGS) ./...

# E2E currently has only devDependencies: its production audit is deliberately
# empty. Audit tooling separately when upgrading it; do not hide runtime findings.
security-npm:
	@cd $(ROOT_DIR)frontend && npm audit --omit=dev
	@cd $(ROOT_DIR)e2e && npm audit --omit=dev

# Exercise failure propagation without network access or installing scanners.
test-security:
	@cd $(ROOT_DIR) && python3 -m unittest discover -s tests/security -p 'test_*.py'

# Same skip condition and reasoning as test-android above.
lint-android:
	@if [ -z "$$ANDROID_HOME" ] && [ ! -f "$(ROOT_DIR)android/local.properties" ]; then \
		echo "SKIP lint-android: no Android SDK found (ANDROID_HOME unset, android/local.properties absent)"; \
	else \
		cd $(ROOT_DIR)android && ./gradlew lintDebug; \
	fi

# Builds the debug APK the owner can still sideload by hand. Signed Internal
# delivery uses android-delivery.json and the shared local delivery service.
android-apk:
	@cd $(ROOT_DIR)android && ./gradlew assembleDebug

# This suite mutates a live stack (creates/deletes meals, rewrites settings,
# writes records against hcw-wip), so a typo here is a real edit, not a test
# failure someone shrugs off. Gated into `lint` rather than left advisory,
# because an advisory check that nobody has to pass is a check nobody reads.
lint-e2e: $(ROOT_DIR)e2e/node_modules/.install-stamp
	@cd $(ROOT_DIR)e2e && npm run typecheck --silent

run-backend: build
	@HCW_DBPATH=$(ROOT_DIR)hcw.db \
	HCW_JWT_SECRET=devsecret \
	HCW_COOKIE_SECURE=false \
	HCW_SEED_USERS="TestFamily:alice:pass1,TestFamily:bob:pass2" \
	$(ROOT_DIR)/backend/bin/hcw server
