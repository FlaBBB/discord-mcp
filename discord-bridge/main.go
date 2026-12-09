// Command discord-bridge is a local, on-demand REST proxy and bounded cache for
// one or more Discord accounts. It never opens a gateway connection.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/accounts"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/api"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/bridge"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/config"
	"github.com/FlaBBB/discord-mcp/discord-bridge/internal/store"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		cmdServe(os.Args[2:])
	case "add":
		cmdAdd(os.Args[2:])
	case "list", "ls":
		cmdList(os.Args[2:])
	case "default", "use":
		cmdDefault(os.Args[2:])
	case "remove", "rm", "delete":
		cmdRemove(os.Args[2:])
	case "version", "--version", "-version":
		fmt.Println(version)
	case "help", "--help", "-h":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "discord-bridge: unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `discord-bridge - on-demand Discord REST bridge

Usage:
  discord-bridge add [--mode bot|user] [--token-stdin]
  discord-bridge list [--verify]
  discord-bridge default <username|id>
  discord-bridge remove <username|id> [--db path]
  discord-bridge serve [flags]
  discord-bridge version

Run "discord-bridge <command> --help" for command flags.
`)
}

func cmdServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfg := config.Default()
	accountsPath := mustAccountsPath()
	fs.StringVar(&cfg.Addr, "addr", cfg.Addr, "local API bind address")
	fs.StringVar(&cfg.APIToken, "api-token", cfg.APIToken, "optional bearer token for the local API")
	fs.StringVar(&cfg.DBPath, "db", cfg.DBPath, "SQLite cache path")
	fs.StringVar(&cfg.DownloadDir, "downloads", cfg.DownloadDir, "attachment download directory")
	fs.IntVar(&cfg.MaxDownloadMB, "max-download-mb", cfg.MaxDownloadMB, "attachment size limit in MB")
	fs.IntVar(&cfg.CacheRetentionDays, "cache-retention-days", cfg.CacheRetentionDays, "cache age limit (0 = forever)")
	fs.IntVar(&cfg.CacheMaxPerChannel, "cache-max-per-channel", cfg.CacheMaxPerChannel, "messages kept per channel (0 = unlimited)")
	fs.IntVar(&cfg.CacheMaxMessages, "cache-max-messages", cfg.CacheMaxMessages, "messages kept per account (0 = unlimited)")
	logLevel := fs.String("log-level", "info", "debug, info, warn or error")
	fs.StringVar(&accountsPath, "accounts-file", accountsPath, "accounts file path")
	_ = fs.Parse(args)

	level, err := config.ParseLevel(*logLevel)
	if err != nil {
		fatal("%v", err)
	}
	cfg.LogLevel = level
	if err := cfg.Validate(); err != nil {
		fatal("configuration: %v", err)
	}
	logger := newLogger(cfg.LogLevel)

	if !config.IsLoopback(cfg.Addr) && cfg.APIToken == "" {
		fatal("refusing to expose the API on %s without --api-token", cfg.Addr)
	}

	st, err := store.New(cfg.DBPath)
	if err != nil {
		fatal("open cache: %v", err)
	}
	manager, err := bridge.NewManager(accountsPath, cfg, st, logger)
	if err != nil {
		_ = st.Close()
		fatal("load accounts: %v", err)
	}
	configured, err := manager.Accounts()
	if err != nil {
		manager.Close()
		_ = st.Close()
		fatal("load accounts: %v", err)
	}
	if len(configured) == 0 {
		manager.Close()
		_ = st.Close()
		fatal("no Discord accounts configured; run: discord-bridge add --mode bot")
	}

	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           api.New(manager, logger, cfg.APIToken, version).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      10 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("bridge API listening",
			"url", "http://"+cfg.Addr+"/api",
			"accounts", len(configured),
			"accounts_file", accountsPath,
		)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	var runErr error
	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case runErr = <-serverErr:
		logger.Error("API server stopped", "err", runErr)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP shutdown", "err", err)
	}
	manager.Close()
	if err := st.Close(); err != nil {
		logger.Error("cache shutdown", "err", err)
	}
	if runErr != nil {
		os.Exit(1)
	}
}

func cmdAdd(args []string) {
	fs := flag.NewFlagSet("add", flag.ExitOnError)
	accountsPath := mustAccountsPath()
	fs.StringVar(&accountsPath, "accounts-file", accountsPath, "accounts file path")
	modeRaw := fs.String("mode", "bot", "bot or user")
	tokenStdin := fs.Bool("token-stdin", false, "read the token from stdin instead of prompting")
	_ = fs.Parse(args)
	if fs.NArg() != 0 {
		usage()
		os.Exit(2)
	}
	mode := config.Mode(strings.ToLower(*modeRaw))
	if mode != config.ModeBot && mode != config.ModeUser {
		fatal("--mode must be bot or user")
	}

	token, err := readToken(*tokenStdin)
	if err != nil {
		fatal("%v", err)
	}
	if token == "" {
		fatal("token is empty")
	}
	user, err := bridge.CheckToken(mode, token)
	if err != nil {
		fatal("%v", err)
	}

	key := user.Username
	if !accounts.ValidName(key) {
		key = user.ID
	}
	reg, err := accounts.Load(accountsPath)
	if err != nil {
		fatal("%v", err)
	}
	added, err := reg.Upsert(accounts.Account{
		ID:         user.ID,
		Username:   user.Username,
		GlobalName: user.GlobalName,
		Name:       key,
		Mode:       mode,
		Token:      token,
	})
	if err != nil {
		fatal("%v", err)
	}
	if err := reg.Save(); err != nil {
		fatal("%v", err)
	}
	verb := "Updated"
	if added {
		verb = "Added"
	}
	fmt.Printf("%s %s (%s)\n", verb, user.Username, mode)
}

func cmdList(args []string) {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	accountsPath := mustAccountsPath()
	fs.StringVar(&accountsPath, "accounts-file", accountsPath, "accounts file path")
	verify := fs.Bool("verify", false, "check every token with Discord")
	_ = fs.Parse(args)

	reg, err := accounts.Load(accountsPath)
	if err != nil {
		fatal("%v", err)
	}
	list := reg.Accounts()
	if len(list) == 0 {
		fmt.Println("No accounts configured.")
		return
	}
	fmt.Printf("%-20s %-24s %-6s %-8s %s\n", "ID", "USERNAME", "MODE", "DEFAULT", "STATUS")
	for _, a := range list {
		id, username := a.ID, a.Username
		defaultMark := ""
		if a.Name == reg.Default() {
			defaultMark = "*"
		}
		status := ""
		if *verify {
			user, err := bridge.CheckToken(a.Mode, a.Token)
			switch {
			case err != nil:
				status = "error: " + err.Error()
			case a.ID != "" && a.ID != user.ID:
				status = "error: token belongs to " + user.Username
			default:
				if id == "" {
					id = user.ID
				}
				if username == "" {
					username = user.Username
				}
				status = "ok"
			}
		}
		if id == "" {
			id = "-"
		}
		if username == "" {
			username = "-"
		}
		fmt.Printf("%-20s %-24s %-6s %-8s %s\n", id, username, a.Mode, defaultMark, status)
	}
}

func cmdDefault(args []string) {
	fs := flag.NewFlagSet("default", flag.ExitOnError)
	accountsPath := mustAccountsPath()
	fs.StringVar(&accountsPath, "accounts-file", accountsPath, "accounts file path")
	query, flagArgs := nameAndFlags(args)
	_ = fs.Parse(flagArgs)
	if query == "" && fs.NArg() == 1 {
		query = strings.TrimSpace(fs.Arg(0))
	} else if query == "" || fs.NArg() != 0 {
		usage()
		os.Exit(2)
	}
	reg, err := accounts.Load(accountsPath)
	if err != nil {
		fatal("%v", err)
	}
	account, err := reg.Resolve(query)
	if err != nil {
		fatal("%v", err)
	}
	if err := reg.SetDefault(account.Name); err != nil {
		fatal("%v", err)
	}
	if err := reg.Save(); err != nil {
		fatal("%v", err)
	}
	fmt.Printf("Default account: %s\n", account.Label())
}

func cmdRemove(args []string) {
	fs := flag.NewFlagSet("remove", flag.ExitOnError)
	accountsPath := mustAccountsPath()
	cfg := config.Default()
	fs.StringVar(&accountsPath, "accounts-file", accountsPath, "accounts file path")
	fs.StringVar(&cfg.DBPath, "db", cfg.DBPath, "cache database path")
	query, flagArgs := nameAndFlags(args)
	_ = fs.Parse(flagArgs)
	if query == "" && fs.NArg() == 1 {
		query = strings.TrimSpace(fs.Arg(0))
	} else if query == "" || fs.NArg() != 0 {
		usage()
		os.Exit(2)
	}
	reg, err := accounts.Load(accountsPath)
	if err != nil {
		fatal("%v", err)
	}
	account, err := reg.Resolve(query)
	if err != nil {
		fatal("%v", err)
	}
	if _, err := reg.Remove(account.Name); err != nil {
		fatal("%v", err)
	}
	if err := reg.Save(); err != nil {
		fatal("%v", err)
	}

	if _, err := os.Stat(cfg.DBPath); err == nil {
		st, err := store.New(cfg.DBPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: account removed, but cache cleanup failed: %v\n", err)
		} else {
			if err := st.DeleteAccount(account.Name); err != nil {
				fmt.Fprintf(os.Stderr, "warning: account removed, but cache cleanup failed: %v\n", err)
			}
			_ = st.Close()
		}
	}
	fmt.Printf("Removed %s\n", account.Label())
}

func readToken(fromStdin bool) (string, error) {
	if fromStdin {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 16<<10))
		if err != nil {
			return "", fmt.Errorf("read token from stdin: %w", err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(os.Stderr, "Token: ")
		raw, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", fmt.Errorf("read token: %w", err)
		}
		return strings.TrimSpace(string(raw)), nil
	}
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read token: %w", err)
	}
	return strings.TrimSpace(line), nil
}

// nameAndFlags keeps the natural "default USER --accounts-file PATH" form,
// because the standard flag package stops parsing at the first positional argument.
func nameAndFlags(args []string) (string, []string) {
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		return strings.TrimSpace(args[0]), args[1:]
	}
	return "", args
}

func mustAccountsPath() string {
	path, err := accounts.DefaultPath()
	if err != nil {
		fatal("%v", err)
	}
	return path
}

func newLogger(level slog.Level) *slog.Logger {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(logger)
	return logger
}

func fatal(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "discord-bridge: "+format+"\n", args...)
	os.Exit(1)
}
