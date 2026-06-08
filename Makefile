.PHONY: build run test clean

GO = /usr/local/go/bin/go
BIN = bin/autobet-v3

build:
	@mkdir -p bin
	$(GO) build -o $(BIN) ./cmd/autobet-v3

run: build
	./$(BIN) -config configs/

test:
	$(GO) test ./...

clean:
	rm -rf bin/ data/*.db-wal data/*.db-shm

deps:
	$(GO) mod tidy
