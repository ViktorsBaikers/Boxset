# Each recipe is one command that runs the same without make; the comment above it names it. They
# call only docker, docker compose, git, scripts/dev-run.sh and scripts/bench-compare.sh: the host
# needs nothing else.
.PHONY: dev test lint build bench fixtures-record

# docker compose -f compose.dev.yaml up --build --renew-anon-volumes
dev:
	docker compose -f compose.dev.yaml up --build --renew-anon-volumes

# scripts/dev-run.sh --timeout 2700 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -count=1 -p 1 -timeout 2670s ./...'
# scripts/dev-run.sh --timeout 2700 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=1 go test -race -p 2 -count=1 ./internal/... ./cmd/... ./deploy/dev/redact/...'
# scripts/dev-run.sh -- bun --cwd=web run test
test:
	scripts/dev-run.sh --timeout 2700 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -count=1 -p 1 -timeout 2670s ./...'
	scripts/dev-run.sh --timeout 2700 -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=1 go test -race -p 2 -count=1 ./internal/... ./cmd/... ./deploy/dev/redact/...'
	scripts/dev-run.sh -- bun --cwd=web run test

# scripts/dev-run.sh --timeout 1800 -- sh -euc 'env CGO_ENABLED=0 go vet ./...; env CGO_ENABLED=0 golangci-lint run; bun --cwd=web run check; exec bun --cwd=web run check:api'
lint:
	scripts/dev-run.sh --timeout 1800 -- sh -euc 'env CGO_ENABLED=0 go vet ./...; env CGO_ENABLED=0 golangci-lint run; bun --cwd=web run check; exec bun --cwd=web run check:api'

# docker build -f deploy/dev/Dockerfile --target binary --output type=local,dest=bin .
build:
	docker build -f deploy/dev/Dockerfile --target binary --output type=local,dest=bin .

# make bench CPUSET="$(CPUSET)" RUN="$(RUN)" MODE=aa INPUT_RUN="$(INPUT_RUN)" -> exec sh scripts/bench-compare.sh run --inputs "$INPUT_RUN" --mode "$MODE" --cpuset "$CPUSET" --run "$RUN"
bench:
	@sh -eu -c 'case $${MODE:-} in aa|compare|query-slow|write-block) ;; *) echo "bench: MODE must be aa, compare, query-slow or write-block" >&2; exit 2 ;; esac; case $${CPUSET:-} in ""|*[!0-9,-]*) echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2 ;; esac; _ranges=$${CPUSET}; while :; do _item=$${_ranges%%,*}; case $$_item in ""|-*|*-|*--*|*[!0-9-]*) echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2 ;; esac; case $$_item in *-*) _lo=$${_item%%-*}; _hi=$${_item#*-}; case $$_lo in ""|*[!0-9]*) echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2 ;; 0) ;; 0*) echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2 ;; esac; case $$_hi in ""|*[!0-9]*) echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2 ;; 0) ;; 0*) echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2 ;; esac; [ $${#_lo} -le 9 ] || { echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2; }; [ $${#_hi} -le 9 ] || { echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2; }; [ "$$_lo" -le "$$_hi" ] || { echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2; } ;; *) case $$_item in 0) ;; 0*) echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2 ;; esac; [ $${#_item} -le 9 ] || { echo "bench: CPUSET must be digits, commas and ranges" >&2; exit 2; } ;; esac; if [ "$$_ranges" = "$$_item" ]; then break; fi; _ranges=$${_ranges#*,}; done; case $${RUN:-} in docs/spikes/data/bench-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z) ;; *) echo "bench: RUN must be a fresh docs/spikes/data/bench-<UTC> directory" >&2; exit 2 ;; esac; test ! -e "$$RUN" || { echo "bench: RUN already exists" >&2; exit 2; }; test -n "$${INPUT_RUN:-}" || { echo "bench: INPUT_RUN is required; pass the prepared docs/spikes/data/bench-<UTC> output" >&2; exit 2; }; case $${INPUT_RUN:-} in docs/spikes/data/bench-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z) ;; *) echo "bench: INPUT_RUN must be a prepared docs/spikes/data/bench-<UTC> directory" >&2; exit 2 ;; esac; test -s "$$INPUT_RUN/inputs.json" || { echo "bench: INPUT_RUN has no inputs.json" >&2; exit 2; }; exec sh scripts/bench-compare.sh run --inputs "$$INPUT_RUN" --mode "$$MODE" --cpuset "$$CPUSET" --run "$$RUN"'

# scripts/dev-run.sh --write internal/outbound/testdata/fixtures/$(SET) -- env CGO_ENABLED=0 go run ./internal/fixture/record -set $(SET)
fixtures-record:
	scripts/dev-run.sh --write 'internal/outbound/testdata/fixtures/$(SET)' -- env CGO_ENABLED=0 go run ./internal/fixture/record -set '$(SET)'
