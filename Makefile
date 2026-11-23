# family-hub backend. `make ci` is exactly what CodeBuild runs before packaging.
GO          ?= go
# Use exactly the toolchain pinned in go.mod everywhere (laptop, CodeBuild, sam build), so the
# binaries and govulncheck results do not depend on whichever Go the build image ships.
export GOTOOLCHAIN := $(shell awk '/^toolchain /{print $$2}' go.mod)
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.10.0
GITLEAKS    := github.com/zricethezav/gitleaks/v8@v8.30.1
LAMBDA_ENV  := GOOS=linux GOARCH=arm64 CGO_ENABLED=0
LAMBDA_FLAGS := -trimpath -tags lambda.norpc -ldflags="-s -w"

.PHONY: ci fmt-check vet test vuln secrets build clean go-version

ci: fmt-check vet test vuln secrets

go-version:
	$(GO) version

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	$(GO) vet ./...

test:
	$(GO) test -race -count=1 ./...

vuln:
	$(GO) run $(GOVULNCHECK) ./...

# Scans the working tree (CodeBuild receives a zip without .git history).
secrets:
	$(GO) run $(GITLEAKS) dir . --config .gitleaks.toml --redact --no-banner

build:
	@for fn in user user-authorizer user-personality user-family; do \
		$(LAMBDA_ENV) $(GO) build $(LAMBDA_FLAGS) -o bin/$$fn/bootstrap ./cmd/$$fn || exit 1; \
	done

clean:
	rm -rf bin .aws-sam packaged.yaml

# --- SAM build hooks (BuildMethod: makefile). One target per function logical id. ---
build-UserFunction:
	$(LAMBDA_ENV) $(GO) build $(LAMBDA_FLAGS) -o $(ARTIFACTS_DIR)/bootstrap ./cmd/user
build-UserAuthorizerFunction:
	$(LAMBDA_ENV) $(GO) build $(LAMBDA_FLAGS) -o $(ARTIFACTS_DIR)/bootstrap ./cmd/user-authorizer
build-UserPersonalityFunction:
	$(LAMBDA_ENV) $(GO) build $(LAMBDA_FLAGS) -o $(ARTIFACTS_DIR)/bootstrap ./cmd/user-personality
build-UserFamilyFunction:
	$(LAMBDA_ENV) $(GO) build $(LAMBDA_FLAGS) -o $(ARTIFACTS_DIR)/bootstrap ./cmd/user-family
