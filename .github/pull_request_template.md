## What and why

<!-- One topic. Link the issue: Fixes #123. -->

## How it was tested

<!-- The test that fails without this change; anything you tried by hand (cairn system demo?). -->

## Checklist

- [ ] `go build ./...`, `go vet ./...`, `go test -p 4 ./...`, `go test -p 4 -tags e2e ./internal/e2e/` and `golangci-lint run` pass
- [ ] user-visible behaviour is in `docs/guide/`, with the exact CLI command of every new UI action
- [ ] no personal paths, names, hosts or tokens in code, tests or examples
- [ ] no new runtime dependency or external web asset (or an issue agreed to it)
