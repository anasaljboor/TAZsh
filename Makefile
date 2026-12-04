# Dev tools run pinned via `go run`, so nothing needs installing and go.mod stays clean.
GOLANGCI_LINT := go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0
GOSEC         := go run github.com/securego/gosec/v2/cmd/gosec@v2.30.0
GOVULNCHECK   := go run golang.org/x/vuln/cmd/govulncheck@v1.10.0

.PHONY: test lint sec e2e run

test:
	go test -race ./...

lint:
	$(GOLANGCI_LINT) run

sec:
	$(GOSEC) -quiet ./...
	$(GOVULNCHECK) ./...

COMPOSE := docker compose -f e2e/docker-compose.yml

# Fresh key per run, then containers, tests, and teardown even when tests fail.
e2e:
	mkdir -p e2e/testdata && rm -f e2e/testdata/id_ed25519 e2e/testdata/id_ed25519.pub
	ssh-keygen -q -t ed25519 -N '' -C tazsh-e2e -f e2e/testdata/id_ed25519
	$(COMPOSE) up -d --wait
	cd e2e && go test -tags e2e -count=1 -v ./... ; status=$$?; cd .. && $(COMPOSE) down -v; exit $$status

run:
	go run ./cmd/tazsh
