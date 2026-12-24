.PHONY: check fmt-check vet archcheck archcheck-test test chat-e2e formal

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

chat-e2e:
	go test -tags=e2e -count=1 -v -timeout=5m ./e2e/chat

formal:
	bash docs/formal/chat-interrupt/run.sh
	bash docs/formal/local-first-offline/run.sh
