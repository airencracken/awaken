GO ?= go
.PHONY: build tui check

build:
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -buildvcs=false -trimpath -ldflags="-s -w" -o bin/awaken ./cmd/awaken

tui:
	mkdir -p bin
	CGO_ENABLED=0 $(GO) build -buildvcs=false -trimpath -ldflags="-s -w" -tags tui -o bin/awaken-tui ./cmd/awaken

check:
	$(GO) mod tidy -diff
	@files="$$(gofmt -l cmd internal)" || exit 1; if [ -n "$$files" ]; then printf "%s\n" "$$files"; exit 1; fi
	$(GO) vet ./...
	$(GO) vet -tags tui ./...
	$(GO) test -race ./...
	$(GO) test -race -tags tui ./...
