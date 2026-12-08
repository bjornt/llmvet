// Command llmvet is the local code-review tool's command line: a daemon
// (`llmvet serve`) on the reviewer's host, a client (`llmvet [RANGE]`)
// where the repository is, and commands that manage them.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"syscall"

	"llmvet/internal/assets"
	"llmvet/internal/browser"
	"llmvet/internal/client"
	"llmvet/internal/daemon"
	"llmvet/internal/mcp"
	"llmvet/internal/server"
)

// Version is the release; the build stamps it with -ldflags.
var Version = "0.5.0"

const usageText = `usage:
  llmvet [--exit-code] [--json] [RANGE]   review the range (default: uncommitted changes)
  llmvet --review <id>                   reattach to an interrupted review
  llmvet serve [--demo] [--dev-origin URL]
  llmvet open                            open the review UI, logged in
  llmvet token create <name> [--untrusted] | list | revoke <name>
  llmvet mcp                              MCP server over stdio
  llmvet --version`

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		os.Exit(client.Run(context.Background(), client.Options{Version: Version}, nil))
	}
	var code int
	switch args[0] {
	case "serve":
		code = serve(args[1:])
	case "open":
		code = openCmd(args[1:])
	case "token":
		code = token(args[1:])
	case "mcp":
		code = mcpRun()
	case "--version", "version", "-version":
		fmt.Println(Version)
	case "-h", "--help", "help":
		fmt.Fprintln(os.Stderr, usageText)
	default:
		flags, rest, err := clientFlags(args)
		if err != nil {
			fmt.Fprintf(os.Stderr, "llmvet: %v\n%s", err, usageText)
			os.Exit(1)
		}
		os.Exit(client.Run(context.Background(), flags, rest))
	}
	os.Exit(code)
}

// clientFlags parses the client's flags.
func clientFlags(args []string) (client.Options, []string, error) {
	f := flag.NewFlagSet("llmvet", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	o := client.Options{Version: Version, Token: os.Getenv("LLMVET_TOKEN"), Server: os.Getenv("LLMVET_SERVER")}
	f.BoolVar(&o.ExitCode, "exit-code", false, "exit 1 for submit, 0 for approve, 130 for discard, 2 for errors")
	f.BoolVar(&o.JSON, "json", false, "print the decision as JSON")
	f.StringVar(&o.ReviewID, "review", "", "reattach to a review by its id")
	if err := f.Parse(args); err != nil {
		return o, nil, err
	}
	return o, f.Args(), nil
}

// serve runs the daemon until it is interrupted.
func serve(args []string) int {
	f := flag.NewFlagSet("llmvet serve", flag.ContinueOnError)
	f.SetOutput(os.Stderr)
	demo := f.Bool("demo", false, "add an in-memory review with the sample data")
	var devOrigins []string
	var ui string
	f.Func("dev-origin", "an extra Origin the UI accepts (for a dev server); repeatable", func(s string) error {
		devOrigins = append(devOrigins, s)
		return nil
	})
	f.StringVar(&ui, "ui", "", "address to bind the UI on (default: the config's)")
	if err := f.Parse(args); err != nil {
		return 2
	}
	return serveRun(*demo, devOrigins, ui, nil)
}

// serveRun is serve's body; tests pass pre-bound listeners.
func serveRun(demo bool, devOrigins []string, ui string, opts *daemon.Options) int {
	configDir := os.Getenv("LLMVET_CONFIG_DIR")
	if configDir == "" {
		configDir = daemon.ConfigDir()
	}
	cfg, err := daemon.LoadConfig(configDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
		return 1
	}
	if ui != "" {
		if _, _, err := net.SplitHostPort(ui); err != nil {
			fmt.Fprintf(os.Stderr, "llmvet: --ui: %v\n", err)
			return 1
		}
		cfg.UI = ui
	}
	for _, o := range devOrigins {
		fmt.Fprintf(os.Stderr, "llmvet: --dev-origin %s: the UI accepts requests from that origin; use it for development only\n", o)
	}
	// Socket activation: the UI listener and one per client socket.
	if opts == nil {
		ui, clients, err := daemon.TakeActivation(cfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
			return 1
		}
		opts = &daemon.Options{Config: cfg, ConfigDir: configDir, DevOrigins: devOrigins, UIListener: ui, ClientListeners: clients}
	} else {
		opts.Config = cfg
		if opts.ConfigDir == "" {
			opts.ConfigDir = configDir
		}
		opts.DevOrigins = devOrigins
	}
	d, err := daemon.New(*opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
		return 1
	}
	uiHandler, err := server.New(d, assets.FS(), devOrigins)
	if err != nil {
		fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
		return 1
	}
	d.SetUIHandler(uiHandler.Handler())
	if demo {
		if err := d.AddDemoReview(d.URL()); err != nil {
			fmt.Fprintf(os.Stderr, "llmvet: --demo: %v\n", err)
			return 1
		}
	}
	if err := d.Listen(); err != nil {
		fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := d.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
		return 1
	}
	return 0
}

// openCmd logs the reviewer in and opens the UI.
func openCmd(args []string) int {
	addr, origin := client.ServerAddress(os.Getenv("LLMVET_SERVER"))
	code, url, err := client.LoginCode(addr, os.Getenv("LLMVET_TOKEN"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "llmvet: no llmvet service at %s (%s): %v\nStart it with:   systemctl --user enable --now llmvet.socket\nOr in a shell:   llmvet serve\n", addr, origin, err)
		return 1
	}
	target := url + "/login#" + code
	browser.Open(target)
	fmt.Printf("llmvet: opened %s\n", url)
	return 0
}

// token manages the daemon's client tokens.
func token(args []string) int {
	dir := os.Getenv("LLMVET_CONFIG_DIR")
	if dir == "" {
		dir = daemon.ConfigDir()
	}
	path := daemon.TokenPath(dir)
	tokens, err := daemon.LoadTokens(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usageText)
		return 2
	}
	switch args[0] {
	case "create":
		rest := args[1:]
		untrusted := false
		filtered := rest[:0]
		for _, a := range rest {
			switch a {
			case "--untrusted":
				untrusted = true
			default:
				filtered = append(filtered, a)
			}
		}
		if len(filtered) != 1 || filtered[0] == "" {
			fmt.Fprintln(os.Stderr, "usage: llmvet token create <name> [--untrusted]")
			return 2
		}
		name := filtered[0]
		if _, exists := tokens[name]; exists {
			fmt.Fprintf(os.Stderr, "llmvet: a token named %q exists; revoke it first\n", name)
			return 1
		}
		secret, err := daemon.NewToken()
		if err != nil {
			fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
			return 1
		}
		tokens[name] = daemon.TokenRecord{Hash: daemon.HashToken(secret), Untrusted: untrusted}
		if err := daemon.WriteTokens(path, tokens); err != nil {
			fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
			return 1
		}
		fmt.Println(secret)
		return 0
	case "list":
		for name := range tokens {
			trust := "trusted"
			if tokens[name].Untrusted {
				trust = "untrusted"
			}
			fmt.Printf("%s\t%s\n", name, trust)
		}
		return 0
	case "revoke":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: llmvet token revoke <name>")
			return 2
		}
		if _, exists := tokens[args[1]]; !exists {
			fmt.Fprintf(os.Stderr, "llmvet: no token named %q\n", args[1])
			return 1
		}
		delete(tokens, args[1])
		if err := daemon.WriteTokens(path, tokens); err != nil {
			fmt.Fprintf(os.Stderr, "llmvet: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintln(os.Stderr, usageText)
	return 2
}

func mcpRun() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := mcp.Run(ctx, Version); err != nil {
		fmt.Fprintf(os.Stderr, "llmvet mcp: %v\n", err)
		os.Exit(1)
	}
	return 0
}
