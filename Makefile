# Vergil developer tasks. Requires Go, a C compiler (cgo: tree-sitter) and Bun.
.PHONY: all backend test vscode vscode-package check clean

all: backend vscode

backend: ## Build the vergil binary used by the Claude Code plugin
	go build -o plugin/build/vergil ./cmd/vergil

test: ## Run all tests
	go vet ./...
	go test ./...
	cd apps/vscode && bun test

check: test ## Tests plus type-check and plugin validation
	cd apps/vscode && bunx tsc --noEmit
	claude plugin validate plugin

vscode: ## Build the VS Code extension
	cd apps/vscode && bun install --frozen-lockfile && bun run build

vscode-package: vscode ## Package the VS Code extension as a .vsix
	cd apps/vscode && bunx vsce package --no-dependencies

clean:
	rm -rf plugin/build apps/vscode/dist apps/vscode/*.vsix
