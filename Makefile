# Dev tools run pinned via `go run`, so nothing needs installing and go.mod stays clean.
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
GOSEC         := go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0
GOVULNCHECK   := go run golang.org/x/vuln/cmd/govulncheck@v1.10.0
BUF           := go run github.com/bufbuild/buf/cmd/buf@v1.76.0

.PHONY: test lint sec e2e run proto proto-check

test:
	go test -race ./...

lint:
	$(GOLANGCI_LINT) run
	$(BUF) lint

sec:
	$(GOSEC) -quiet -exclude-generated ./...
	$(GOVULNCHECK) ./...

COMPOSE := docker compose -f e2e/docker-compose.yml

# Fresh key per run, then fresh containers (down -v, so no old authorized_keys survives),
# a wait until sshd answers (the healthcheck passes before it does), tests, and teardown even when tests fail.
e2e:
	mkdir -p e2e/testdata && rm -f e2e/testdata/id_ed25519 e2e/testdata/id_ed25519.pub
	ssh-keygen -q -t ed25519 -N '' -C tazsh-e2e -f e2e/testdata/id_ed25519
	$(COMPOSE) down -v
	$(COMPOSE) up -d --wait
	for i in $$(seq 30); do ssh-keyscan -T 2 -p 22220 127.0.0.1 2>/dev/null | grep -q . && exit 0; sleep 1; done; \
		echo "bastion sshd did not answer within 30s"; $(COMPOSE) down -v; exit 1
	cd e2e && go test -tags e2e -count=1 -v ./... ; status=$$?; cd .. && $(COMPOSE) down -v; exit $$status

# Generated code is committed; CI fails when this changes it.
proto:
	$(BUF) generate --clean

# The contract only changes compatibly (docs/ARCHITECTURE.md): FILE rules catch removed, renamed,
# renumbered or retyped fields and enum values. Needs main's history (CI checks out with fetch-depth 0).
proto-check:
	$(BUF) breaking --against '.git#branch=main'

run:
	go run ./cmd/tazsh
