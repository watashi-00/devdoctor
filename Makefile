# devdoctor build and release helpers. Requires GNU make (or compatible).
# On Windows without make, use the plain `go build` commands from the README.

VERSION ?= 0.1.0-dev
LDFLAGS := -s -w -X main.version=$(VERSION)

BINARY := devdoctor
ifeq ($(OS),Windows_NT)
BINARY := devdoctor.exe
endif

.PHONY: build test race vet fmt-check check dist clean

build:
	go build -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/devdoctor

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...

fmt-check:
	@files="$$(gofmt -l .)"; if [ -n "$$files" ]; then echo "gofmt needed:"; echo "$$files"; exit 1; fi

check: fmt-check vet test

# Cross-compile release binaries into dist/ with the version stamped in.
dist:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/devdoctor-windows-amd64.exe ./cmd/devdoctor
	CGO_ENABLED=0 GOOS=windows GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/devdoctor-windows-arm64.exe ./cmd/devdoctor
	CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/devdoctor-darwin-amd64 ./cmd/devdoctor
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/devdoctor-darwin-arm64 ./cmd/devdoctor
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/devdoctor-linux-amd64 ./cmd/devdoctor
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/devdoctor-linux-arm64 ./cmd/devdoctor

clean:
	rm -rf dist devdoctor devdoctor.exe devdoctor.exe~
