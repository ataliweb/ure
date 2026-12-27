MODULE      := github.com/universal-recovery-engine/ure
# Without the "v" of the tag, like the release binaries.
VERSION     ?= $(patsubst v%,%,$(shell git describe --tags --always --dirty 2>/dev/null || echo "0.1.0"))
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

# The test targets rebuild the binary first, so they never run against an old one.
test: build
	CGO_ENABLED=0 go test -count=1 ./...

bench:
	CGO_ENABLED=0 go test -run=^$$ -bench=. -benchmem ./...

test-python: build
	URE_BINARY=$(CURDIR)/$(BINARY) $(PYTHON) -m unittest discover -s sdks/python/tests -v

test-node: build
	URE_BINARY=$(CURDIR)/$(BINARY) npm --prefix sdks/typescript test

# Needs PHP and Composer. One file per "php -l": PHP before 8.3 checks only the first one.
test-php: build
	find sdks/php examples/php_transactional_deploy -name vendor -prune -o -name '*.php' -print0 | xargs -0 -n1 php -l
	cd sdks/php && composer install --no-interaction --no-progress && URE_BINARY=$(CURDIR)/$(BINARY) vendor/bin/phpunit

lint:
	go vet ./...
	@gofmt_out=$$(gofmt -l .); if [ -n "$$gofmt_out" ]; then echo "Unformatted Go files:"; echo "$$gofmt_out"; exit 1; fi

docker-build:
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) --build-arg BUILD_DATE=$(BUILD_DATE) -t ure:$(VERSION) -t ure:latest .

clean:
	rm -rf $(BIN_DIR)/ure $(BIN_DIR)/ure.exe coverage.txt coverage.html sdks/typescript/dist sdks/python/build sdks/python/dist
	find sdks/python -type d -name '__pycache__' -exec rm -rf {} + 2>/dev/null || true
