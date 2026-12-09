BIN    := lchat
PREFIX ?= $(HOME)/.local

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || date +%Y.%m.%d)
BUILD_DATE := $(shell date -u +%Y-%m-%d\ %H:%M\ UTC)
LDFLAGS = -s -w -X main.version=$(VERSION) -X 'main.buildDate=$(BUILD_DATE)'

.PHONY: build test install clean release

build:
	CGO_ENABLED=0 go build -trimpath -ldflags="$(LDFLAGS)" -o $(BIN) .

release:
	./release.sh $(VERSION)

test:
	go vet ./...
	go test ./...

install: build
	install -Dm755 $(BIN) $(PREFIX)/bin/$(BIN)

clean:
	rm -f $(BIN)
