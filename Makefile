# Vergil developer tasks. Requires Go, a C compiler (cgo: tree-sitter) and Bun.
.PHONY: all backend test vscode vscode-package jetbrains check clean notices release-local

all: backend vscode

backend: ## Build the vergil binary used by the Claude Code plugin
	go build -o plugin/build/vergil ./cmd/vergil

test: ## Run all tests
	go vet ./...
	go test ./...
	cd apps/vscode && bun test

check: test ## Tests plus type-check, version and plugin validation
	scripts/version.sh >/dev/null
	cd apps/vscode && bun run check
	claude plugin validate plugin
	claude plugin validate .

vscode: ## Build the VS Code extension
	cd apps/vscode && bun install --frozen-lockfile && bun run build

vscode-package: vscode ## Package the VS Code extension as a .vsix
	cd apps/vscode && bunx vsce package --no-dependencies

# An installed IDE (2025.3) saves downloading one: make jetbrains LOCAL_IDE=/opt/pycharm
GRADLE_IDE := $(if $(LOCAL_IDE),-PlocalIde=$(LOCAL_IDE),)
jetbrains: backend ## Test and build the JetBrains plugin (needs a JDK 21)
	cd apps/jetbrains && ./gradlew test buildPlugin $(GRADLE_IDE)

notices: ## Regenerate THIRD_PARTY_NOTICES.txt
	scripts/notices.sh

# Release artifacts for this machine's platform, as the CI builds them for
# every platform (.github/workflows/release.yml).
GOOS_ := $(shell go env GOOS)
GOARCH_ := $(shell go env GOARCH)
VSCE_TARGET := $(subst windows,win32,$(GOOS_))-$(subst amd64,x64,$(GOARCH_))
EXE := $(if $(filter windows,$(GOOS_)),.exe,)

release-local: notices ## Build the binary, SHA256SUMS and the VSIX for this platform in dist/release
	@version=$$(scripts/version.sh) && mkdir -p dist/release && \
	asset=vergil_$${version}_$(GOOS_)_$(GOARCH_)$(EXE) && \
	CGO_ENABLED=1 go build -trimpath -ldflags "-s -w -X main.version=$$version" -o dist/release/$$asset ./cmd/vergil && \
	(cd dist/release && sha256sum vergil_* > SHA256SUMS) && \
	scripts/package-vsix.sh $(VSCE_TARGET) dist/release/$$asset dist/release && \
	ls -l dist/release

clean:
	rm -rf plugin/build apps/vscode/dist apps/vscode/bin apps/vscode/*.vsix apps/jetbrains/build dist/release
