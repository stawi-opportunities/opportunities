SHELL := /bin/bash

APP_DIRS := apps/crawler apps/api apps/worker apps/frontier-worker apps/matching apps/applications apps/ats apps/calendar

# Pinned Hugo extended for reproducible builds (CF Pages ships an old one).
HUGO_VERSION := 0.160.1
HUGO_BIN     := $(CURDIR)/bin/hugo

.PHONY: deps build test test-integration run-crawler run-api run-worker run-ats run-calendar test-calendar gen-calendar gen-api \
        crawl-once infra-up infra-down \
        ui-deps ui-build ui-dev ui-ats-dev ui-e2e ui-visual ui-visual-update ui-lighthouse ui-design-check \
        opportunity-kinds-link eval-matching eval-matching-snapshot eval-fairness

deps:
	go mod tidy

build:
	for app in $(APP_DIRS); do \
		go build -o bin/$$(basename $$app) ./$$app/cmd; \
	done

test:
	go test ./...

# Run integration tests (requires Docker for testcontainers).
# Slow — ~3-5 minutes for the matching+applications phase 1 suite.
test-integration:
	go test -tags integration -count=1 -timeout 10m ./tests/integration/...

# CV-to-role matching eval (tests/eval/matching/README.md). Needs Docker, a
# catalogue snapshot (eval-matching-snapshot) and the AI gateway root URL.
EVAL_CATALOGUE ?= $(HOME)/.cache/stawi-eval/catalogue.csv.gz
EVAL_FLAGS ?=
eval-matching:
	EVAL_CATALOGUE=$(EVAL_CATALOGUE) EVAL_AI_BASE_URL=$(EVAL_AI_BASE_URL) \
		go test -tags 'integration eval' -count=1 -timeout 60m -run TestMatchingEval -v ./tests/eval/matching/ $(EVAL_FLAGS)

eval-matching-snapshot:
	scripts/eval-matching-snapshot.sh $(EVAL_CATALOGUE)

# Deterministic synthetic fairness eval (no production data, runs in CI).
eval-fairness:
	go test ./tests/eval/fairness -count=1 -v

run-crawler:
	go run ./apps/crawler/cmd

run-api:
	go run ./apps/api/cmd

run-worker:
	go run ./apps/worker/cmd

# Employer ATS (Postgres via DATABASE_URL). Setup migrate, then runtime.
# Example: DATABASE_URL=postgres://postgres:postgres@127.0.0.1:5432/ats?sslmode=disable
run-ats-setup:
	DO_SETUP=true AUTH_REQUIRE_JWT=false go run ./apps/ats/cmd

run-ats:
	AUTH_REQUIRE_JWT=false HTTP_ADDR=:8095 \
	  CALENDAR_SERVICE_URI=$${CALENDAR_SERVICE_URI:-http://127.0.0.1:8096} \
	  CALENDAR_SERVICE_DIRECT=true \
	  go run ./apps/ats/cmd

ui-ats-dev:
	cd ui/ats && npm install --no-audit --no-fund && npm run dev

test-ats:
	go test ./apps/ats/... -count=1 -timeout 10m

run-calendar-setup:
	DO_SETUP=true AUTH_REQUIRE_JWT=false go run ./apps/calendar/cmd

run-calendar:
	AUTH_REQUIRE_JWT=false HTTP_ADDR=:8096 go run ./apps/calendar/cmd

test-calendar:
	go test ./apps/calendar/... -count=1 -timeout 10m

gen-calendar:
	cd apps/calendar/proto && buf generate

# Regenerate Connect + protobuf for ATS (requires buf CLI).
gen-ats:
	cd apps/ats/proto && buf generate

# Regenerate the api's OpportunitiesAdminService and its Keto OPL class
# (opl/opportunities; ship it to deployment.manifests keto namespaces.ts).
gen-api:
	cd apps/api/proto && buf generate
	cd apps/api/proto && buf build -o /dev/stdout | go run github.com/antinvestor/common/tools/generate-opl@c7f55e3 ../../../opl/opportunities

# One-shot structured crawl into job_ingest_queue (worker drains to opportunities).
# Examples:
#   make crawl-once ARGS='-all-apis -max-items 100'
#   make crawl-once ARGS='-type remoteok'
crawl-once:
	go run ./cmd/crawl-once $(ARGS)

infra-up:
	docker compose -f deploy/docker-compose.yml up -d

infra-down:
	docker compose -f deploy/docker-compose.yml down -v

# ---- UI -------------------------------------------------------------------
# The UI is two builds glued together: Vite compiles the React app into
# ui/static/app/ and writes ui/data/app_manifest.json; Hugo then renders the
# shell pages and picks up that manifest via site.Data.app_manifest.

ui-deps:
	cd ui       && npm install --no-audit --no-fund
	cd ui/app   && npm install --no-audit --no-fund
	cd ui/admin && npm install --no-audit --no-fund

# Downloads pinned Hugo extended to bin/hugo (Linux x86_64). Both the CF
# Pages build env and the maintainer's workstation are linux-amd64 today, so
# a single archive covers both. Cached after first fetch.
$(HUGO_BIN):
	@mkdir -p bin
	@echo "[hugo] fetching Hugo extended $(HUGO_VERSION)..."
	@curl -fsSL \
		https://github.com/gohugoio/hugo/releases/download/v$(HUGO_VERSION)/hugo_extended_$(HUGO_VERSION)_linux-amd64.tar.gz \
		| tar -xz -C bin hugo
	@chmod +x $(HUGO_BIN)

# Produces ui/public/ — the artifact Cloudflare Pages serves.
# CF Pages build command: `make ui-build` (from repo root).
# Two npm installs: ui/ hosts PostCSS+Tailwind (Hugo's css.PostCSS pipe shells
# out to `npx postcss`); ui/app/ hosts the React app itself.
ui-build: $(HUGO_BIN)
	cd ui       && npm ci --prefer-offline --no-audit --no-fund
	cd ui/app   && npm ci --prefer-offline --no-audit --no-fund
	cd ui/admin && npm ci --prefer-offline --no-audit --no-fund
	cd ui/app   && npm run build
	cd ui/admin && npm run build
	cd ui/ats   && npm ci --prefer-offline --no-audit --no-fund
	cd ui/ats   && VITE_OIDC_ISSUER=https://oauth2.stawi.org \
		VITE_OIDC_CLIENT_ID=d7is2kspf2t7cl19qlp0 \
		VITE_OIDC_INSTALLATION_ID=d7gi6lkpf2t67dlsqreg \
		VITE_API_BASE_URL=https://api.stawi.org/ats \
		npm run build
	# The OIDC redirect is <origin>/ats/auth/callback/ (auth.ts), so sign-in
	# completes on whichever host the employer is on; register each host's
	# callback on the Hydra client.
	# CF Pages serves existing files before _redirects. Nested /ats/* paths
	# 404 unless a real file exists; OIDC lands on /ats/auth/callback/.
	mkdir -p ui/static/ats/auth/callback
	cp ui/static/ats/index.html ui/static/ats/auth/callback/index.html
	cd ui       && npm run css:build
	cd ui       && $(HUGO_BIN) --minify

# Browser e2e against the built site (run `make ui-build` first): the site's
# Worker (wrangler dev) serves ui/public with _redirects/_headers, Playwright drives the
# system Chrome (CHROME=/path to override), the API is mocked from fixtures.
ui-e2e:
	cd ui/e2e && PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 npm ci --no-audit --no-fund
	cd ui/e2e && npx playwright test

# Visual regression (390 and 1440, light and dark) in the pinned Playwright
# image; run `make ui-build` first. ui-visual-update rewrites the baselines.
ui-visual:
	ui/e2e/visual.sh

ui-visual-update:
	ui/e2e/visual.sh --update

# Design-system checks: palette lock and token contrast.
ui-design-check:
	cd ui && node design/lint-colors.mjs && node --test design/*.test.mjs

# Lighthouse budget gate (ui/e2e/lighthouse-budget.json) on the built site.
ui-lighthouse:
	cd ui/e2e && LIGHTHOUSE=1 npx playwright test tests/lighthouse.spec.ts --project=desktop

# Vite :5173 (app) / :5174 (admin) + Hugo :5171 + CF-redirects proxy :5170.
# Browser entrypoint is always http://localhost:5170/ (proxy applies the
# same splat rewrites as Cloudflare Pages `_redirects` so /jobs/<slug>
# hydrates the detail shell).
# - OIDC: Development partition SPA client (not production d7is…qlp0).
# - API: Vite dev proxy (ui/app/vite.config.ts) avoids browser CORS.
ui-dev: $(HUGO_BIN)
	@trap 'kill 0' EXIT INT TERM; \
		(cd ui/app   && npm run dev) & \
		(cd ui/admin && npm run dev) & \
		(cd ui && \
			HUGO_PARAMS_oidcClientID=d7is2kspf2t7cl19qlpg \
			HUGO_PARAMS_oidcInstallationID=d7gi6lkpf2t67dlsqrhg \
			HUGO_PARAMS_oidcRedirectURI=http://localhost:5170/auth/callback/ \
			HUGO_PARAMS_apiURL=http://localhost:5173/jobs-api \
			HUGO_PARAMS_candidatesAPIURL=http://localhost:5173/candidates-api \
			$(HUGO_BIN) server --bind 127.0.0.1 --port 5171 --disableFastRender) & \
		(cd ui && HUGO_ORIGIN=http://127.0.0.1:5171 LISTEN_PORT=5170 node scripts/local-redirects.mjs) & \
		wait

# ---- Opportunity kinds ----------------------------------------------------
# Stages the opportunity-kinds YAML registry at /tmp/opportunity-kinds for
# local dev. In production these YAMLs ship as a ConfigMap mounted at
# /etc/opportunity-kinds (the OPPORTUNITY_KINDS_DIR default).
opportunity-kinds-link:
	@mkdir -p /tmp/opportunity-kinds
	@cp -f definitions/opportunity-kinds/*.yaml /tmp/opportunity-kinds/
	@echo "Linked opportunity-kinds to /tmp/opportunity-kinds"

# Cloudflare Worker deploy targets (cf-check, cf-deploy, cf-verify, cf-cutover).
# The Worker serves ui/public and runs the functions/ handlers (see
# worker/index.ts). See antinvestor/common Makefile.cloudflare and its
# Pages-to-Workers runbook.
CF_WORKER_NAME   := stawicv
CF_CONFIG        := wrangler.jsonc
CF_ASSETS_DIR    := ui/public
CF_DOMAIN        := stawicv.com
CF_PAGES_PROJECT := opportunities-prod
CF_MAKEFILE      := .tmp/Makefile.cloudflare
ifeq (,$(wildcard $(CF_MAKEFILE)))
  $(shell mkdir -p .tmp && curl -sSfL https://raw.githubusercontent.com/antinvestor/common/main/Makefile.cloudflare -o $(CF_MAKEFILE))
endif
-include $(CF_MAKEFILE)
