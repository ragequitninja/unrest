# Tool versions are pinned in tools/go.mod and run with `go tool`, so nothing
# needs installing except Go, Node and golangci-lint.

TOOL    := go tool -modfile=tools/go.mod
NAME    := unrest
VERSION ?= dev
LINUX   := CGO_ENABLED=0 GOOS=linux GOARCH=amd64
CHECKS  := generated vet lint test ui names

.PHONY: generate generate-go generate-ui build build-ui run check $(CHECKS)

# The server, the queries and the page's types. The output is checked in.
generate: generate-go generate-ui

generate-go:
	$(TOOL) oapi-codegen -config internal/api/oapi-codegen.yaml api/openapi.yaml
	$(TOOL) sqlc generate -f internal/repository/sqlc.yaml

generate-ui:
	npm --prefix ui run generate

# The release's daemon in bin/ and the page in ui/dist.
# Without -buildvcs=false a git checkout and a plain copy give different bytes.
build: build-ui
	$(LINUX) go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=$(VERSION)" -o bin/$(NAME) ./cmd/$(NAME)

build-ui:
	npm --prefix ui run build

# The page and the daemon on a fake server at http://127.0.0.1:8090.
# ARGS=-empty gives a new install.
run:
	go run ./cmd/dev $(ARGS)

# RESTIC_BIN=/path/to/restic adds the tests against real restic. On Linux those
# that restore need root, which TESTFLAGS="-exec 'sudo env RESTIC_BIN=$RESTIC_BIN'"
# gives the test binaries alone.
test:
	go test $(TESTFLAGS) ./...

vet:
	go vet ./...
	$(LINUX) go vet ./...

lint:
	golangci-lint run ./...
	$(LINUX) golangci-lint run ./...

ui:
	npm --prefix ui run typecheck
	npm --prefix ui test

# What is generated is compared with a copy, as there may be no git here.
generated:
	@rm -rf bin/was && mkdir -p bin/was
	@cp -R internal/api/api.gen.go internal/repository/db ui/src/api/schema.d.ts bin/was/
	@$(MAKE) -s generate
	@cmp internal/api/api.gen.go bin/was/api.gen.go
	@diff -r internal/repository/db bin/was/db
	@cmp ui/src/api/schema.d.ts bin/was/schema.d.ts
	@rm -rf bin/was

names:
	@! grep -rIil 'g[a]ble' . --exclude=PLAN.md --exclude-dir=node_modules --exclude-dir=.git --exclude-dir=.dev --exclude-dir=bin --exclude-dir=dist

# Everything a change has to pass.
check: $(CHECKS)
