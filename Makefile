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

# ponytail: stub until sshx exists; upgrade path is openssh-server containers driving ./e2e/... (spec TBD).
e2e:
	@echo "no e2e tests yet"

run:
	go run ./cmd/tazsh
