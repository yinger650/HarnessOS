BASE ?= origin/main
BIN := dist
.PHONY: bootstrap generate drift check integration web-test web-build build smoke mac-test package ci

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

web/node_modules/.hos-installed: web/package.json web/package-lock.json
	npm ci --prefix web --ignore-scripts --no-audit --no-fund --prefer-offline
	touch $@

web-build: web/node_modules/.hos-installed
	npm run build --prefix web

build: web-build
	mkdir -p $(BIN)
	go build -buildvcs=false -mod=readonly -trimpath -o $(BIN)/hos ./cmd/hos
	go build -buildvcs=false -mod=readonly -trimpath -o $(BIN)/hosd ./cmd/hosd
	go build -buildvcs=false -mod=readonly -trimpath -o $(BIN)/hos-demo ./cmd/hos-demo

smoke: build
	$(BIN)/hos --version
	$(BIN)/hosd --version
	@for manifest in examples/worker.yaml examples/job.yaml examples/managed.yaml; do $(BIN)/hos validate "$$manifest" || exit 1; done
	HOS_BIN_DIR="$(CURDIR)/$(BIN)" bash tools/try-m1.sh --check

mac-test: smoke
	@test "$$(uname -s)" = Darwin || { echo 'BLOCKED: macOS required' >&2; exit 1; }
	go test -mod=readonly -count=1 ./...
	python3 tests/test_host.py HostTest.test_real_worker_lifecycle HostTest.test_sessions_optimistic_writes_and_events HostTest.test_recovery_and_private_home HostTest.test_job_history_replay_and_isolation HostTest.test_managed_readonly_and_guards HostTest.test_action_timeout_and_retry HostTest.test_bad_job_final HostTest.test_terminal_frame_and_live_revision HostTest.test_adopt_after_crash
	@if [ "$$GITHUB_HEAD_REF" = "hos/B03-metrics" ] || [ "$$HOS_MAC_ACCEPTANCE" = "1" ]; then HOS_T14_STEADY=1 go test -v -mod=readonly -count=1 -run "^TestProcessGroupFixture$$" ./internal/metrics; fi

ci: drift smoke
	test -z "$$(gofmt -l contracts/*.go cmd/*/*.go)"
	go vet -mod=readonly ./...
	go test -mod=readonly -count=1 ./...

package: smoke
	cp tools/try-m1.sh LICENSE $(BIN)/
	cp docs/11-m1.md $(BIN)/README.md
	tar -czf "$(BIN)/harnessos-dev-$$(go env GOOS)-$$(go env GOARCH).tar.gz" -C $(BIN) hos hosd hos-demo try-m1.sh README.md LICENSE
