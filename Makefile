BINARY := om
# Stamped into main.version so a deployed binary's manifest version
# identifies its source commit, not just its (non-reproducible) bytes —
# see deploy.sh's om_binary_is_rebuild.
GIT_COMMIT := $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X main.version=$(GIT_COMMIT)

.PHONY: build test lint gate install clean deploy

build:
	go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/om

# The hygiene scan reads git's file list, which the test cache cannot see, so
# its package runs uncached as a step of its own (om-q23s).
test:
	go test ./...
	go test -count=1 ./internal/hygiene

lint:
	test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet ./...

# The pre-submit gate: lint then test, as separate sequential sub-makes so the
# order holds under make -j and a lint failure stops before tests run. The
# landing worker and polecat presubmit both call this.
gate:
	$(MAKE) lint
	$(MAKE) test

# Builds and installs the om binary, and nothing else. It used to run
# deploy.sh --check --all-rigs first, gating the install on harness drift;
# that refinery no longer exists, so on a clean tree the check reported
# drift for every rig and every install needed FORCE=1 (om-ffc). FORCE=1
# is still accepted (it is now a no-op). Harness deploys live in `make
# deploy`.
install:
	@echo "Harness drift check retired: the refinery it deployed to was removed from the town (om-ffc); installing the binary only."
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
