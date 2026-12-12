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

.PHONY: build install test dist
