VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
GO ?= go
export CGO_ENABLED = 0

.PHONY: build test test-x11 vet install cross clean

build:
	$(GO) build -ldflags "$(LDFLAGS)" -o bin/clipdepot ./cmd/clipdepot

test:
	$(GO) test ./...

test-x11:
	CLIPDEPOT_X11_TEST=1 $(GO) test -count=1 ./...

vet:
	$(GO) vet ./...

install: build
	mkdir -p $(HOME)/.local/bin
	install -m755 bin/clipdepot $(HOME)/.local/bin/clipdepot

cross:
	GOOS=darwin GOARCH=arm64 $(GO) build -o /dev/null ./cmd/clipdepot
	GOOS=windows GOARCH=amd64 $(GO) build -o /dev/null ./cmd/clipdepot

clean:
	rm -rf bin dist
