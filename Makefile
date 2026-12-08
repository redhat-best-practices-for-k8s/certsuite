# There are four main groups of operations provided by this Makefile: build,
# clean, run and tasks.
#
# Build operations will create artifacts from code. This includes things such
# as binaries, mock files, or catalogs of CNF tests.
#
# Clean operations remove the results of the build tasks, or other files not
# considered permanent.
#
# Run operations provide shortcuts to execute built binaries in common
# configurations or with default options. They are part convenience and part
# documentation.
#
# Tasks provide shortcuts to common operations that occur frequently during
# development. This includes running configured linters and executing unit
# tests.
GO_PACKAGES=$(shell go list ./... | grep -v vendor)

# Default values
REGISTRY_LOCAL?=localhost
REGISTRY?=quay.io
CERTSUITE_IMAGE_NAME?=redhat-best-practices-for-k8s/certsuite
CERTSUITE_IMAGE_NAME_LEGACY?=testnetworkfunction/certsuite
IMAGE_TAG?=localtest
.PHONY: all clean test build
.PHONY: \
	build-certsuite-tool \
	build-certsuite-tool-debug \
	check-scenario-readme \
	coverage-html \
	fmt \
	generate \
	lint \
	markdownlint \
	run-scenario \
	update-rhcos-versions \
	vet \
	yamllint

# Gets default value of $GOBIN if not explicitly set
GO_PATH=$(shell go env GOPATH)
ifeq (,$(shell go env GOBIN))
	GOBIN=${GO_PATH}/bin
else
	GOBIN=$(shell go env GOBIN)
endif

COMMON_GO_ARGS=-race
GIT_COMMIT=$(shell script/create-version-files.sh)
GIT_RELEASE=$(shell script/get-git-release.sh)
GIT_PREVIOUS_RELEASE=$(shell script/get-git-previous-release.sh)
CLAIM_FORMAT_VERSION=$(shell script/get-claim-version.sh)
GOLANGCI_VERSION=v2.15.0
LINKER_CERTSUITE_RELEASE_FLAGS=-X github.com/redhat-best-practices-for-k8s/certsuite/pkg/versions.GitCommit=${GIT_COMMIT}
LINKER_CERTSUITE_RELEASE_FLAGS+= -X github.com/redhat-best-practices-for-k8s/certsuite/pkg/versions.GitRelease=${GIT_RELEASE}
LINKER_CERTSUITE_RELEASE_FLAGS+= -X github.com/redhat-best-practices-for-k8s/certsuite/pkg/versions.GitPreviousRelease=${GIT_PREVIOUS_RELEASE}
LINKER_CERTSUITE_RELEASE_FLAGS+= -X github.com/redhat-best-practices-for-k8s/certsuite/pkg/versions.ClaimFormatVersion=${CLAIM_FORMAT_VERSION}
BASH_SCRIPTS=$(shell find . -name "*.sh" -not -path "./.git/*")
PARSER_RELEASE=$(shell jq -r .parserTag version.json)
RESULTS_HTML_URL=https://raw.githubusercontent.com/redhat-best-practices-for-k8s/parser/${PARSER_RELEASE}/html/results.html

all: build

build: build-certsuite-tool

build-certsuite-tool: results-html
	PATH="${PATH}:${GOBIN}" go build -ldflags "${LINKER_CERTSUITE_RELEASE_FLAGS}" -o certsuite -v cmd/certsuite/main.go
	git restore internal/results/html/results.html

build-darwin-arm64: results-html
	PATH="${PATH}:${GOBIN}" GOOS=darwin GOARCH=arm64 go build -ldflags "${LINKER_CERTSUITE_RELEASE_FLAGS}" -o certsuite -v cmd/certsuite/main.go
	git restore internal/results/html/results.html

# Cleans up auto-generated and report files
clean:
	go clean && rm -f all-releases.txt cover.out claim.json certsuite/claim.json \
		certsuite/claimjson.js certsuite/certsuites_junit.xml \
		certsuite/results.html jsontest-cli latest-release-tag.txt \
		release-tag.txt test-out.json certsuite

# Runs configured linters
lint:
	checkmake --config=.checkmake Makefile
	golangci-lint run --timeout 10m0s
	hadolint Dockerfile
	shfmt -d script
	typos
	markdownlint '**/*.md'
	$(MAKE) check-scenario-readme
	yamllint --no-warnings .
	shellcheck --format=gcc ${BASH_SCRIPTS}

# Runs markdownlint only
markdownlint:
	markdownlint '**/*.md'

# Runs yamllint only
yamllint:
	yamllint --no-warnings .

# Builds and runs unit tests
test: coverage-qe
	./script/create-missing-test-files.sh
	go build ${COMMON_GO_ARGS} ./...
	UNIT_TEST=true go test -coverprofile=cover.out.tmp ./...

coverage-html: test
	cat cover.out.tmp | grep -v _moq.go >cover.out
	go tool cover -html cover.out

coverage-qe: build-certsuite-tool
	./certsuite generate qe-coverage-report

# Generates the test catalog in Markdown
build-catalog-md: build-certsuite-tool
	./certsuite generate catalog markdown >CATALOG.md

# Validates all links in CATALOG.md
check-catalog-links:
	@echo "Validating all links in CATALOG.md..."
	@./script/test-catalog-links.sh CATALOG.md

# Validates that the generated scenario coverage README and batch manifests are current
check-scenario-readme:
	python3 .github/actions/test-scenarios/generate-readme.py --check
	python3 .github/actions/test-scenarios/batches/generate-manifests.py --check
	python3 .github/actions/test-scenarios/batches/operators/generate-manifests.py --check

# Runs the smoke scenarios whose name or path contains NAME, e.g.
# make run-scenario NAME=networking/tls-minimum-version
run-scenario:
	@test -n "$(NAME)" || { echo "Usage: make run-scenario NAME=<name or path substring>"; exit 2; }
	.github/actions/test-scenarios/run-scenarios.sh --only "$(NAME)"

# Builds the Certsuite binary with debug flags
build-certsuite-tool-debug: results-html
	PATH="${PATH}:${GOBIN}" go build -gcflags "all=-N -l" -ldflags "${LINKER_CERTSUITE_RELEASE_FLAGS} -extldflags '-z relro -z now'" -o certsuite -v cmd/certsuite/main.go
	git restore internal/results/html/results.html

install-mac-brew-tools:
	brew install \
		checkmake \
		golangci-lint \
		hadolint \
		shfmt

# Checks if golangci-lint is installed
install-lint:
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint is not installed. Please install it: https://golangci-lint.run/welcome/install/"; exit 1; }

install-shfmt:
	go install mvdan.cc/sh/v3/cmd/shfmt@v3.15.0

vet:
	go vet ${GO_PACKAGES}

# Formats Go source code
fmt:
	go fmt ${GO_PACKAGES}

generate:
	go generate ./...

update-rhcos-versions:
	./script/rhcos_versions.sh

OCT_IMAGE=quay.io/redhat-best-practices-for-k8s/oct:latest
REPO_DIR=$(shell pwd)

get-db:
	mkdir -p ${REPO_DIR}/offline-db
	docker pull ${OCT_IMAGE}
	docker run -v ${REPO_DIR}/offline-db:/tmp/dump:Z --user $(shell id -u):$(shell id -g) --env OCT_DUMP_ONLY=true ${OCT_IMAGE}
delete-db:
	rm -rf ${REPO_DIR}/offline-db

# Runs against whatever architecture the host is
build-image-local:
	docker build --pull --no-cache \
		-t ${REGISTRY_LOCAL}/${CERTSUITE_IMAGE_NAME}:${IMAGE_TAG} \
		-t ${REGISTRY}/${CERTSUITE_IMAGE_NAME}:${IMAGE_TAG} \
		-t ${REGISTRY_LOCAL}/${CERTSUITE_IMAGE_NAME_LEGACY}:${IMAGE_TAG} \
		-t ${REGISTRY}/${CERTSUITE_IMAGE_NAME_LEGACY}:${IMAGE_TAG} \
		-f Dockerfile .

# Acts differently depending on the host architecture
# Mac vs Linux
results-html:
	if [ "$(shell uname)" = "Darwin" ]; then \
		curl -s -O --output-dir internal/results/html ${RESULTS_HTML_URL}; \
	else \
		curl -s -o internal/results/html/results.html ${RESULTS_HTML_URL}; \
	fi

check-results:
	./certsuite check results
