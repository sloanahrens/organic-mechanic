BINARY := om
# Stamped into main.version so a deployed binary's manifest version
# identifies its source commit, not just its (non-reproducible) bytes —
# see deploy.sh's om_binary_is_rebuild.
GIT_COMMIT := $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X main.version=$(GIT_COMMIT)

.PHONY: build test lint gate install clean deploy

build:
	go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/om

test:
	go test ./...

lint:
	test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet ./...

# The pre-submit gate: lint then test, as separate sequential sub-makes so the
# order holds under make -j and a lint failure stops before tests run. The
# landing worker and polecat presubmit both call this.
gate:
	$(MAKE) lint
	$(MAKE) test

install:
	@if [ -z "$$(command -v deploy.sh 2>/dev/null)" ]; then \
		DEPLOY_SH="$(CURDIR)/contrib/gastown/deploy.sh"; \
	else \
		DEPLOY_SH="deploy.sh"; \
	fi; \
	if [ "$(FORCE)" != "1" ]; then \
		echo "Running manifest drift check (set FORCE=1 to override)..."; \
		$$DEPLOY_SH --check --all-rigs --town "$(TOWN)" || { \
			echo "Manifest drift detected. Set FORCE=1 to install anyway."; \
			exit 1; \
		}; \
	fi; \
	go install -ldflags "$(LDFLAGS)" ./cmd/om

clean:
	rm -rf bin

deploy:
	@if [ -z "$$(command -v deploy.sh 2>/dev/null)" ]; then \
		DEPLOY_SH="$(CURDIR)/contrib/gastown/deploy.sh"; \
	else \
		DEPLOY_SH="deploy.sh"; \
	fi; \
	echo "Installing om binary..."; \
	go install -ldflags "$(LDFLAGS)" ./cmd/om; \
	echo "Deploying and re-stamping all rigs..."; \
	$$DEPLOY_SH --all-rigs --notify --town "$(TOWN)"; \
	echo "Re-checking manifest status..."; \
	$$DEPLOY_SH --check --all-rigs --town "$(TOWN)"
