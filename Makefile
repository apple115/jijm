.PHONY: check fmt-check vet archcheck archcheck-test test test-race fuzz chat-e2e formal formal-anchors verify

ARCHCHECK_BIN := .cache/bin/archcheck

check: vet archcheck test

fmt-check:
	@unformatted="$$(git ls-files -z --cached --others --exclude-standard -- '*.go' | xargs -0 gofmt -l)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt reported unformatted files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

vet:
	go vet ./...

archcheck-test:
	cd tools/archcheck && go test ./...

archcheck: archcheck-test
	@mkdir -p .cache/bin
	cd tools/archcheck && go build -o ../../$(ARCHCHECK_BIN) ./cmd/archcheck
	./$(ARCHCHECK_BIN) ./...

test:
	go test -count=1 -timeout=10m ./...

test-race:
	go test -race -p 2 -count=1 -timeout=20m ./internal/doc ./internal/localsync ./internal/localstore ./internal/blobstore ./internal/cron ./internal/remote ./internal/hostcore ./internal/app ./internal/model ./internal/core ./internal/schedule

FUZZ_TIME ?= 30s

fuzz:
	go test -run=^$$ -fuzz=FuzzWorkspaceMerge -fuzztime=$(FUZZ_TIME) ./internal/doc
	go test -run=^$$ -fuzz=FuzzWorkspaceSnapshotJSON -fuzztime=$(FUZZ_TIME) ./internal/doc
	go test -run=^$$ -fuzz=FuzzWorkspaceOpApply -fuzztime=$(FUZZ_TIME) ./internal/doc
	go test -run=^$$ -fuzz=FuzzReassemblerChunks -fuzztime=$(FUZZ_TIME) ./internal/localsync

chat-e2e:
	go test -tags=e2e -count=1 -v -timeout=5m ./e2e/chat

formal-anchors:
	./scripts/formal-anchors.sh

formal: formal-anchors
	bash docs/formal/chat-interrupt/run.sh
	bash docs/formal/local-first-offline/run.sh
	bash docs/formal/transport-sharing/run.sh
	bash docs/formal/merge-algebra/run.sh
	bash docs/formal/sync-divergence/run.sh

verify: check formal
