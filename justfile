build:
    go build -trimpath -ldflags "-X github.com/mrqwer/cairn/v3/internal/cli.Version=$(git describe --always --dirty)" -o bin/cairn ./cmd/cairn

test:
    go test ./...

# timed performance targets (knowledge, redactor, config hub, TUI and web budgets); never run under -race
perf:
    CAIRN_PERF=1 go test -count=1 -v -run 'Perf|LargeInputStaysFast' ./internal/knowledge/ ./internal/agents/index/ ./internal/confighub/
    CAIRN_PERF=1 go test -count=1 -v -run Perf ./internal/ui/tui/ ./internal/web/
    CAIRN_PERF=1 go test -tags e2e -count=1 -v -run 'KnowledgeGeneratedVault5000|ConfighubLarge|UIWebRSS' ./internal/e2e/
    CAIRN_PERF=1 go test -count=1 -v -run 'LargeDocLinear|HugeArrayElemEdit' ./internal/confighub/jsonedit/ ./internal/confighub/tomledit/

lint:
    golangci-lint run
    GOOS=darwin go vet ./...
    GOOS=darwin go vet -tags e2e ./internal/e2e/

install:
    sudo install -m 0755 -o root -g root bin/cairn /usr/local/bin/cairn
