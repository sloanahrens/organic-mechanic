BINARY := om

.PHONY: build test lint install clean deploy

build:
	go build -o bin/$(BINARY) ./cmd/om

test:
	go test ./...

lint:
	test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet ./...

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
	go install ./cmd/om

clean:
	rm -rf bin

deploy:
	@if [ -z "$$(command -v deploy.sh 2>/dev/null)" ]; then \
		DEPLOY_SH="$(CURDIR)/contrib/gastown/deploy.sh"; \
	else \
		DEPLOY_SH="deploy.sh"; \
	fi; \
	echo "Installing om binary..."; \
	go install ./cmd/om; \
	echo "Deploying and re-stamping all rigs..."; \
	$$DEPLOY_SH --all-rigs --rubric "$$(pwd)/mayor/rig/.om.json" --notify --town "$(TOWN)"; \
	echo "Re-checking manifest status..."; \
	$$DEPLOY_SH --check --all-rigs --town "$(TOWN)"
