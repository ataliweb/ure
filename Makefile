MODULE      := github.com/universal-recovery-engine/ure
VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "0.1.0")
COMMIT      ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "dev")
BUILD_DATE  ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ" 2>/dev/null || echo "unknown")

BIN_DIR     := bin
ifeq ($(OS),Windows_NT)
  EXE       := .exe
  PYTHON    ?= py
else
  EXE       :=
  PYTHON    ?= python3
endif
BINARY      := $(BIN_DIR)/ure$(EXE)
LDFLAGS     := -s -w -X '$(MODULE)/internal/version.Version=$(VERSION)' -X '$(MODULE)/internal/version.Commit=$(COMMIT)' -X '$(MODULE)/internal/version.BuildDate=$(BUILD_DATE)'

.PHONY: all build test bench test-python test-node test-php lint docker-build clean

all: build

build:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BINARY) ./cmd/ure

test:
	CGO_ENABLED=0 go test -count=1 ./...

bench:
	CGO_ENABLED=0 go test -run=^$$ -bench=. -benchmem ./...

test-python:
	URE_BINARY=$(CURDIR)/$(BINARY) $(PYTHON) -m unittest discover -s sdks/python/tests -v

test-node:
	URE_BINARY=$(CURDIR)/$(BINARY) node --test sdks/typescript/tests/sdk.test.mjs

test-php:
	@command -v php >/dev/null 2>&1 || { echo "php not installed; skipping PHP syntax check"; exit 0; }
	@find sdks/php examples/php_transactional_deploy -name '*.php' -exec php -l {} +
	@if [ -x sdks/php/vendor/bin/phpunit ]; then cd sdks/php && ./vendor/bin/phpunit; else echo "PHPUnit not installed; syntax check passed."; fi

lint:
	go vet ./...
	@gofmt_out=$$(gofmt -l .); if [ -n "$$gofmt_out" ]; then echo "Unformatted Go files:"; echo "$$gofmt_out"; exit 1; fi

docker-build:
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t ure:$(VERSION) -t ure:latest .

clean:
	rm -rf $(BIN_DIR)/ure $(BIN_DIR)/ure.exe coverage.txt coverage.html sdks/typescript/dist sdks/python/build sdks/python/dist
	find sdks/python -type d -name '__pycache__' -exec rm -rf {} + 2>/dev/null || true
