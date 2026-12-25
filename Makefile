# oxa — top-level Makefile.
# Most targets activate once go/go.mod exists (M3). The `vectors` target
# activates at M2.

GO_MOD := go/go.mod

# Helper: run the go command in go/, or print the not-yet-available notice.
# $(1) = command to run inside go/ ; $(2) = target name ; $(3) = milestone
define go_target
	@if [ -f $(GO_MOD) ]; then \
		cd go && $(1); \
	else \
		echo "$(2): not yet available — activates at milestone $(3) (no $(GO_MOD) yet)."; \
	fi
endef

.PHONY: test vectors lint fmt check-modulepath check-constants check-codex-fields check-docs test-python test-ts test-ts-architecture test-ts-node test-ts-web test-ts-package test-ts-consumer release-ts lint-ts fmt-ts bench

test:
	$(call go_target,go test ./...,$@,M3)

bench:
	python3 -B benchmarks/run.py $(BENCH_ARGS)

test-python:
	@if [ -d python/src ]; then \
		cd python && PYTHONPATH=src python3 -m unittest discover -s tests; \
	else \
		echo "test-python: python/src directory not found."; \
		exit 1; \
	fi

vectors:
	$(call go_target,go run ./cmd/veccheck -root ..,$@,M2)

check-constants:
	python3 scripts/check-constants.py

# 五语言的 Codex 字段表由 docs/codex-metadata-fields.json 生成；此处只比对不写入。
check-codex-fields:
	python3 scripts/generate-codex-fields.py --check

check-docs:
	python3 scripts/check-docs.py

lint: check-constants check-codex-fields check-docs
	$(call go_target,go vet ./...,$@,M3)

fmt:
	$(call go_target,gofmt -l .,$@,M3)

check-modulepath:
	@echo "check-modulepath: scanning Go module files for placeholder markers..."
	@found=0; \
	for f in go/go.mod go/*/go.mod; do \
		[ -f "$$f" ] || continue; \
		if grep -nE 'GH_USER|github\.com/oxa-protocol/' "$$f"; then found=1; fi; \
	done; \
	if [ "$$found" -eq 1 ]; then \
		echo "check-modulepath: placeholder module path found (see above)."; \
		exit 1; \
	else \
		echo "check-modulepath: none found (no Go module files yet, or clean)."; \
	fi


test-ts:
	@if [ -f ts/package.json ]; then cd ts && npm run test:node; else echo "test-ts: ts/package.json not found."; exit 1; fi

test-ts-architecture:
	@if [ -f ts/package.json ]; then cd ts && npm run test:architecture; else echo "test-ts-architecture: ts/package.json not found."; exit 1; fi

test-ts-node:
	@if [ -f ts/package.json ]; then cd ts && npm run test:node; else echo "test-ts-node: ts/package.json not found."; exit 1; fi

test-ts-web:
	@if [ -f ts/package.json ]; then cd ts && npm run test:web; else echo "test-ts-web: ts/package.json not found."; exit 1; fi

test-ts-package:
	@if [ -f ts/package.json ]; then cd ts && npm run test:package; else echo "test-ts-package: ts/package.json not found."; exit 1; fi

test-ts-consumer:
	@if [ -f ts/package.json ]; then cd ts && npm run test:consumer; else echo "test-ts-consumer: ts/package.json not found."; exit 1; fi

release-ts:
	@if [ -f ts/package.json ]; then cd ts && npm run release:check; else echo "release-ts: ts/package.json not found."; exit 1; fi

lint-ts:
	@if [ -f ts/package.json ]; then cd ts && npm run lint; else echo "lint-ts: ts/package.json not found."; exit 1; fi

fmt-ts:
	@if [ -f ts/package.json ]; then cd ts && npm run fmt; else echo "fmt-ts: ts/package.json not found."; exit 1; fi
