// Command vergil is the Vergil backend: MCP server, Claude Code hook handler
// and IDE backend in one binary.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Type-Here/vergil/internal/config"
	"github.com/Type-Here/vergil/internal/hook"
	"github.com/Type-Here/vergil/internal/mcpserver"
	"github.com/Type-Here/vergil/internal/rpc"
	"github.com/Type-Here/vergil/internal/signals"
	"github.com/Type-Here/vergil/internal/step"
	"github.com/Type-Here/vergil/internal/store"
)

var version = "0.1.0-dev"

const usage = `usage:
  vergil mcp   [--root DIR]        run the MCP server on stdio
  vergil hook  pre-tool-use|post-tool-use|stop|user-prompt-submit
                                   handle a Claude Code hook event (JSON on stdin)
  vergil serve [--root DIR]        run the IDE backend (JSON-RPC on stdio)
  vergil version
`

func rootFlag(args []string) string {
	fs := flag.NewFlagSet("vergil", flag.ExitOnError)
	def := os.Getenv("VERGIL_PROJECT_DIR")
	if !store.Expanded(def) { // unset, or a placeholder the agent did not expand
		wd, _ := os.Getwd()
		def = store.FindRoot(wd)
	}
	root := fs.String("root", def, "project root")
	fs.Parse(args)
	return *root
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing command\n%s", usage)
	}
	signals.Version = version
	switch args[0] {
	case "mcp":
		st, err := store.New(rootFlag(args[1:]))
		if err != nil {
			return err
		}
		cfg, err := config.Load(st.Root)
		if err != nil {
			// A broken config file must not take the tools away: warn and use the defaults.
			fmt.Fprintln(os.Stderr, "vergil: config:", err)
		}
		mcpserver.Version = version
		return mcpserver.New(st, cfg).Run(context.Background(), &mcp.StdioTransport{})
	case "serve":
		st, err := store.New(rootFlag(args[1:]))
		if err != nil {
			return err
		}
		ctx, stop := context.WithCancel(context.Background())
		defer stop()
		go step.Beat(ctx, st)
		return (&rpc.Handler{Store: st, Version: version}).Serve(os.Stdin, os.Stdout)
	case "hook":
		if len(args) < 2 {
			return fmt.Errorf("missing hook event\n%s", usage)
		}
		switch args[1] {
		case "pre-tool-use":
			return hook.PreToolUse(os.Stdin, os.Stdout)
		case "post-tool-use":
			return hook.PostToolUse(os.Stdin, os.Stdout)
		case "stop":
			return hook.Stop(os.Stdin, os.Stdout)
		case "user-prompt-submit":
			return hook.UserPromptSubmit(os.Stdin, os.Stdout)
		}
		return fmt.Errorf("unknown hook event %q", args[1])
	case "version", "--version":
		fmt.Println(version)
		return nil
	}
	return fmt.Errorf("unknown command %q\n%s", args[0], usage)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		// Hooks must never break Claude's turn: report on stderr, exit 1 (non-blocking).
		fmt.Fprintln(os.Stderr, "vergil:", err)
		os.Exit(1)
	}
}
