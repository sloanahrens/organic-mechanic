BINARY := om

.PHONY: build test lint install clean

build:
	go build -o bin/$(BINARY) ./cmd/om

test:
	go test ./...

lint:
	test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet ./...

install:
	go install ./cmd/om

clean:
	rm -rf bin
