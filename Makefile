BIN_DIR := bin

.PHONY: fmt vet lint test build check clean

fmt:
	golangci-lint fmt ./...
	cd cli && golangci-lint fmt --config ../.golangci.yml ./...

vet:
	go vet ./... ./cli/...

lint:
	golangci-lint run ./...
	cd cli && golangci-lint run --config ../.golangci.yml ./...

test:
	go test -race -count=1 ./... ./cli/...

build:
	mkdir -p $(BIN_DIR)
	go build -o $(BIN_DIR)/hanaakari ./cli/cmd/hanaakari

check: vet lint test

clean:
	rm -rf $(BIN_DIR)
