# Dev tools run pinned via `go run`, so nothing needs installing and go.mod stays clean.
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
GOSEC         := go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0
GOVULNCHECK   := go run golang.org/x/vuln/cmd/govulncheck@v1.10.0
BUF           := go run github.com/bufbuild/buf/cmd/buf@v1.76.0

.PHONY: test lint sec nocgo e2e run proto proto-check gui gui-dev gui-frontend gui-test gui-lint gui-sec

# gui/bind (the desktop bridge) is in the gui module but needs no cgo: the core targets cover it.
test:
	go test -race ./...
	cd gui && go test -race ./bind/...

lint:
	$(GOLANGCI_LINT) run
	cd gui && $(GOLANGCI_LINT) run --config ../.golangci.yml ./bind/...
	$(BUF) lint

sec:
	$(GOSEC) -quiet -exclude-generated ./...
	$(GOVULNCHECK) ./...
	cd gui && $(GOSEC) -quiet ./bind/... && $(GOVULNCHECK) ./bind/...

# The core stays cgo-free; only gui/ uses cgo (docs/decisions/2026-12-07-cgo-for-gui.md). Two checks, because
# a cgo-off build alone passes when a file importing "C" is simply left out of it:
# no package outside gui/, dependencies included, has cgo files; and the core builds and tests with cgo off.
nocgo:
	@bad=$$(CGO_ENABLED=1 go list -tags e2e -deps -test -f '{{if and .CgoFiles (not .Standard)}}{{.ImportPath}}{{end}}' ./...); \
		if [ -n "$$bad" ]; then echo "cgo outside gui/ (docs/decisions/2026-12-07-cgo-for-gui.md):"; echo "$$bad"; exit 1; fi
	CGO_ENABLED=0 go build ./...
	CGO_ENABLED=0 go test ./cmd/... ./app/... ./internal/... ./gen/...

COMPOSE := docker compose -f e2e/docker-compose.yml

# Fresh key per run, then fresh containers (down -v, so no old authorized_keys survives),
# a wait until sshd answers (the healthcheck passes before it does), tests, and teardown even when tests fail.
# The image is pulled once before up: both services use it, and two parallel pulls of it once hung CI with every
# layer pulled and no container started. up is bounded (60 s) and cleans up when it fails; a hung test panics after
# 5 min with every goroutine's stack.
e2e:
	mkdir -p e2e/testdata && rm -f e2e/testdata/id_ed25519 e2e/testdata/id_ed25519.pub
	ssh-keygen -q -t ed25519 -N '' -C tazsh-e2e -f e2e/testdata/id_ed25519
	$(COMPOSE) down -v
	for img in $$($(COMPOSE) config --images | sort -u); do docker pull --quiet "$$img" || exit 1; done
	$(COMPOSE) up -d --wait --wait-timeout 60 || { $(COMPOSE) logs; $(COMPOSE) down -v; exit 1; }
	for i in $$(seq 30); do ssh-keyscan -T 2 -p 22220 127.0.0.1 2>/dev/null | grep -q . && exit 0; sleep 1; done; \
		echo "bastion sshd did not answer within 30s"; $(COMPOSE) down -v; exit 1
	cd e2e && go test -tags e2e -count=1 -timeout 5m -v ./... ; status=$$?; cd .. && $(COMPOSE) down -v; exit $$status

# Generated code is committed; CI fails when this changes it. The frontend's protobuf-es plugin
# comes from gui/frontend/node_modules (buf.gen.yaml).
proto: gui/frontend/node_modules
	$(BUF) generate --clean

# The contract only changes compatibly (docs/ARCHITECTURE.md): FILE rules catch removed, renamed,
# renumbered or retyped fields and enum values. Needs main's history (CI checks out with fetch-depth 0).
proto-check:
	$(BUF) breaking --against '.git#branch=main'

run:
	go run ./cmd/tazsh

# Desktop app (spec 008): its own Go module in gui/ (Wails needs cgo), the frontend in gui/frontend.
# `npm ci` installs exactly package-lock.json. Go packages are named, not ./...: node_modules holds Go files.
FRONTEND := gui/frontend
GUI_PKGS := . ./bind/...
GUI_BIN  := bin/tazsh-gui
ifeq ($(OS),Windows_NT)
GUI_BIN     := bin/tazsh-gui.exe
GUI_LDFLAGS := -H windowsgui
endif
# macOS: build and link for the oldest macOS Go 1.26 supports, so the cgo objects and Go's own agree.
ifeq ($(shell uname -s),Darwin)
gui gui-dev gui-test gui-lint gui-sec: export MACOSX_DEPLOYMENT_TARGET := 13.0
gui gui-dev gui-test gui-lint gui-sec: export CGO_LDFLAGS := -mmacosx-version-min=13.0
endif

# Reinstalled whenever package-lock.json changes.
$(FRONTEND)/node_modules: $(FRONTEND)/package-lock.json
	cd $(FRONTEND) && npm ci --no-audit --no-fund
	touch $@

# The Go side embeds frontend/dist, so every gui target builds the frontend first.
gui-frontend: $(FRONTEND)/node_modules
	cd $(FRONTEND) && npm run build

# The production tag leaves out Wails' dev mode (dev server proxy, dev tools).
gui: gui-frontend
	cd gui && go build -tags production -ldflags "$(GUI_LDFLAGS)" -o ../$(GUI_BIN) .

# Hot reload: Vite serves the frontend on loopback; the app (a dev build) loads it from there.
gui-dev: gui-frontend
	cd $(FRONTEND) && npx vite & pid=$$!; trap 'kill $$pid' EXIT; \
		cd gui && FRONTEND_DEVSERVER_URL=http://127.0.0.1:9245 go run .

# Vitest, then Playwright against the built frontend in the installed Chrome, then the Go tests that
# need Wails (cgo): the frontend's transport against Wails' real bindings.
gui-test: gui-frontend
	cd $(FRONTEND) && npm test
	cd gui && go test -count=1 .

gui-lint: gui-frontend
	cd $(FRONTEND) && npm run lint
	cd gui && $(GOLANGCI_LINT) run --config ../.golangci.yml $(GUI_PKGS)

gui-sec: gui-frontend
	cd gui && $(GOSEC) -quiet $(GUI_PKGS) && $(GOVULNCHECK) $(GUI_PKGS)
