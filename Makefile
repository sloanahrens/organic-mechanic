BINARY := om
# Stamped into main.version so the binary's version identifies its source
# commit, not just its (non-reproducible) bytes.
GIT_COMMIT := $(shell git rev-parse HEAD 2>/dev/null || echo unknown)
LDFLAGS := -X main.version=$(GIT_COMMIT)

.PHONY: build test lint gate redbase-print install clean

build:
	go build -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/om

# The hygiene scan reads git's file list, which the test cache cannot see, so
# its package runs uncached as a step of its own (om-q23s).
test:
	go test ./...
	go test -count=1 ./internal/hygiene

lint:
	@out="$$(gofmt -l . 2>&1)" && test -z "$$out" || { echo "$$out"; exit 1; }
	go vet ./...

# The pre-submit gate: lint then test, as separate sequential sub-makes so the
# order holds under make -j and a lint failure stops before tests run. The
# landing worker and polecat presubmit both call this.
gate:
	$(MAKE) lint
	$(MAKE) test
	$(MAKE) redbase-print

# Prints the red-on-base check result for a land/* candidate; rejects nothing.
redbase-print:
	@case "$$GITHUB_REF" in refs/heads/land/*) \
	  start=$$(date +%s); unshallow=; \
	  if [ "$$(git rev-parse --is-shallow-repository)" = true ]; then unshallow=--unshallow; fi; \
	  git fetch --no-tags $$unshallow origin +refs/heads/main:refs/remotes/origin/main && \
	  GOPROXY="$$GITHUB_SERVER_URL/api/packages/$$GITHUB_REPOSITORY_OWNER/go,https://proxy.golang.org,direct" \
	  GOPRIVATE=gt.local GONOPROXY=none GONOSUMDB=gt.local go run gt.local/testpolicy/cmd/redbase@v0.1.8; \
	  echo "redbase-print: exit $$?, $$(( $$(date +%s) - start ))s, print only" ;; \
	esac

# Builds and installs the om binary, and nothing else. It used to gate the
# install on a harness drift check; that refinery no longer exists, so on a
# clean tree the check reported drift for every rig and every install needed
# FORCE=1 (om-ffc). FORCE=1 is still accepted (it is now a no-op).
install:
	@echo "Harness drift check retired: the refinery it deployed to was removed from the town (om-ffc); installing the binary only."
	go install -ldflags "$(LDFLAGS)" ./cmd/om

clean:
	rm -rf bin
