.PHONY: build test fmt vet linux

build:
	go build -o bin/pstack-autosync ./cmd/pstack-autosync

test:
	go test ./...

fmt:
	gofmt -w cmd internal

vet:
	go vet ./...

linux:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -o bin/pstack-autosync-linux-amd64 ./cmd/pstack-autosync
