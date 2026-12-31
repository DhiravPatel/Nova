# `make help` lists the targets. Tools are run by their exact version and
# never installed.
VERSION  ?= 0.1.0-dev
FUZZTIME ?= 20s
OUT      ?= dist
SLOT     ?=
# Go as in go.mod or newer; versions are built with exactly this one, because it
# has the corrections of the standard library.
export GOTOOLCHAIN ?= go1.26.12
GOLANGCI = github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.16.0
VULN     = golang.org/x/vuln/cmd/govulncheck@v1.11.0
GITLEAKS = github.com/zricethezav/gitleaks/v8@v8.30.1
LICENSER = github.com/google/go-licenses/v2@v2.0.1
ACTIONS  = github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
ALLOWED  = AGPL-3.0,Apache-2.0,BSD-2-Clause,BSD-3-Clause,ISC,MIT,MPL-2.0

.PHONY: help build web dev test vet lint fuzz holes secrets licences scripts packages clean
help: ## This list
	@grep -E '^[a-z]+:.*##' Makefile | sed 's/:.*## /\t/' | expand -t 12
build: ## The program for this computer
	$(SLOT) go build -trimpath -ldflags "-X main.version=$(VERSION)" -o $(OUT)/nova ./cmd/nova
web: ## The interface, which the program carries inside
	cd web && npm ci --ignore-scripts && npm run build
dev: ## All parts below ./.dev, as the present user
	go run -tags novadev ./cmd/nova dev
test: ## Tests of the program
	$(SLOT) go test -timeout 10m ./...
vet: ## Suspicious code
	$(SLOT) go vet ./...
lint: ## Rules for code, as it is built for servers
	GOBIN=$(abspath $(OUT))/tools go install $(GOLANGCI)
	$(SLOT) env GOOS=linux $(OUT)/tools/golangci-lint run ./...
fuzz: ## Spoiled data for everything that reads foreign data
	@set -e; for p in $$(grep -rl --include='*_test.go' '^func Fuzz' internal | xargs -n1 dirname | sort -u); do \
	  for f in $$(grep -h -o '^func Fuzz[A-Za-z0-9_]*' $$p/*_test.go | sed 's/func //'); do \
	    echo "$$p $$f"; $(SLOT) go test ./$$p -run '^$$' -fuzz "^$$f$$" -fuzztime $(FUZZTIME); done; done
holes: ## Known holes in building blocks
	GOBIN=$(abspath $(OUT))/tools go install $(VULN)
	$(SLOT) env GOOS=linux $(OUT)/tools/govulncheck ./cmd/nova
	cd web && npm audit --audit-level=high
secrets: ## Secrets that were committed by mistake
	$(SLOT) go run $(GITLEAKS) git --redact --no-banner .
licences: ## Licences that do not fit
	GOBIN=$(abspath $(OUT))/tools go install $(LICENSER)
	$(SLOT) env GOOS=linux $(OUT)/tools/go-licenses check ./cmd/nova --ignore github.com/nova-desktop/nova --allowed_licenses=$(ALLOWED)
scripts: ## Scripts and workflows
	shellcheck -s sh packaging/install.sh tools/release/repo.sh test/linux/versions.sh packaging/scripts/*.sh
	shellcheck -s bash test/linux/cycle.sh test/linux/container.sh
	$(SLOT) go run $(ACTIONS)
packages: web ## deb and rpm for amd64 and arm64
	SOURCE_DATE_EPOCH=$${SOURCE_DATE_EPOCH:-$$(git log -1 --format=%ct)} $(SLOT) go run ./tools/release package -version $(VERSION) -out $(OUT)
clean: ## Built files
	rm -rf $(OUT)
