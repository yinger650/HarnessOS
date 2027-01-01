BASE ?= origin/main
BIN := dist
.PHONY: bootstrap generate drift check integration web-test build smoke mac-test package ci

bootstrap:
	python3 -m pip install -r requirements-dev.txt
	go mod download
	go mod verify
	npm ci --ignore-scripts --no-audit --no-fund

generate:
	python3 tools/generate.py

drift:
	python3 tools/generate.py --check

check:
	bash tools/verify.sh "$(BASE)"

integration:
	python3 -m unittest discover -s tests -p test_contracts.py -v

web-test:
	python3 -m unittest discover -s tests -p test_contracts.py -k test_typescript_round_trip_and_drift

build:
	mkdir -p $(BIN)
	go build -buildvcs=false -mod=readonly -trimpath -o $(BIN)/hos ./cmd/hos
	go build -buildvcs=false -mod=readonly -trimpath -o $(BIN)/hosd ./cmd/hosd

smoke: build
	$(BIN)/hos --version
	$(BIN)/hosd --version
	@for manifest in examples/worker.yaml examples/job.yaml examples/managed.yaml; do $(BIN)/hos validate "$$manifest" || exit 1; done

mac-test: smoke
	@test "$$(uname -s)" = Darwin || { echo 'BLOCKED: macOS required' >&2; exit 1; }
	go test -mod=readonly -count=1 ./...
	@if [ "$$GITHUB_HEAD_REF" = "hos/B03-metrics" ] || [ "$$HOS_MAC_ACCEPTANCE" = "1" ]; then HOS_T14_STEADY=1 go test -v -mod=readonly -count=1 -run "^TestProcessGroupFixture$$" ./internal/metrics; fi

ci: drift smoke
	test -z "$$(gofmt -l contracts/*.go cmd/*/*.go)"
	go vet -mod=readonly ./...
	go test -mod=readonly -count=1 ./...

package: smoke
	tar -czf "$(BIN)/harnessos-dev-$$(go env GOOS)-$$(go env GOARCH).tar.gz" -C $(BIN) hos hosd
