BIN := agent-agent

build:
	go build -trimpath -ldflags "-s -w" -o $(BIN) .

install: build
	./$(BIN) install $(ARGS)

test:
	go vet ./...
	go test ./...

dist:
	mkdir -p dist
	GOOS=darwin GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o dist/$(BIN)-darwin-arm64 .
	GOOS=darwin GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/$(BIN)-darwin-amd64 .
	GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/$(BIN)-linux-amd64 .
	GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o dist/$(BIN)-linux-arm64 .

# claude-ping by itself, to copy to a remote box for `claude-ping heartbeat`
ping:
	mkdir -p dist
	GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/claude-ping-linux-amd64 ./cmd/claude-ping
	GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o dist/claude-ping-linux-arm64 ./cmd/claude-ping

.PHONY: build install test dist ping
