.PHONY: build test fmt vet linux model model-teeth

build:
	go build -o bin/issue-autosync ./cmd/issue-autosync

test:
	go test ./...

fmt:
	gofmt -w cmd internal

vet:
	go vet ./...

linux: export GOOS = linux
linux: export GOARCH = amd64
linux: export CGO_ENABLED = 0
linux:
	go build -trimpath -o bin/issue-autosync-linux-amd64 ./cmd/issue-autosync

JAR_URL := https://github.com/tlaplus/tlaplus/releases/download/v1.7.4/tla2tools.jar
JAR := $(CURDIR)/.cache/tla2tools.jar

$(JAR):
	mkdir .cache
	curl -fsSL -o "$(JAR)" "$(JAR_URL)"

model: $(JAR)
	go test ./internal/model -run 'TestModelHoldsForSingleHost|TestModelLeaseKeepsTwoHostsSafe|TestModelRequiresAGateBeforeLanding' -count=1 -v

model-teeth: $(JAR)
	go test ./internal/model -run 'TestModelFindsDoubleClaimAcrossHosts|TestModelShowsDroppedGateBreaksDone|TestModelShowsLandingOnAStaleGate|TestModelShowsLandingWithoutAGate' -count=1 -v