BIN      := bin/otak
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X main.version=$(VERSION)

.PHONY: all build test vet fuzz dist bench clean

all: vet test build

build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/otak

test:
	go test ./...

vet:
	go vet ./...

fuzz:
	go test ./internal/format -run=NONE -fuzz=FuzzFrame -fuzztime=20s

dist:
	mkdir -p dist
	GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/otak-linux-amd64   ./cmd/otak
	GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/otak-linux-arm64   ./cmd/otak
	GOOS=darwin  GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/otak-darwin-amd64  ./cmd/otak
	GOOS=darwin  GOARCH=arm64 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/otak-darwin-arm64  ./cmd/otak
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/otak-windows-amd64.exe ./cmd/otak
	GOOS=windows GOARCH=arm64 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/otak-windows-arm64.exe ./cmd/otak

bench:
	go run ./bench

clean:
	rm -rf bin dist
