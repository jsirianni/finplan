// Finplan serves a financial planner on IPv4.
package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"finplan/internal/config"
	"finplan/internal/storage"
	"finplan/internal/web"
	"github.com/spf13/cobra"
)

var exit = os.Exit

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.UserConfigDir); err != nil {
		exit(1)
	}
}

func run(ctx context.Context, args []string, output, diagnostics io.Writer, configDir func() (string, error)) error {
	return start(ctx, args, output, diagnostics, configDir, net.Listen)
}

func start(ctx context.Context, args []string, output, diagnostics io.Writer, configDir func() (string, error), listen func(string, string) (net.Listener, error)) error {
	return startWithDatabase(ctx, args, output, diagnostics, configDir, listen, openDatabase)
}

type databaseOpener func(config.Database) (*storage.Store, string, error)

func startWithDatabase(ctx context.Context, args []string, output, diagnostics io.Writer, configDir func() (string, error), listen func(string, string) (net.Listener, error), open databaseOpener) error {
	logs := newLogs(output, diagnostics)
	root := &cobra.Command{
		Use: "finplan", Short: "Serve the Finplan financial planner", Args: cobra.NoArgs,
		SilenceUsage: true, SilenceErrors: true,
	}
	root.SetArgs(append([]string{}, args...))
	root.SetOut(output)
	root.SetErr(diagnostics)
	root.CompletionOptions.DisableDefaultCmd = true
	// Cobra still registers a hidden command for both completion request names.
	// Its parser can write raw arguments directly to process stderr.
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if cmd.Name() == cobra.ShellCompRequestCmd {
			return errors.New("shell completion is disabled")
		}
		return nil
	}
	config.Flags(root.PersistentFlags(), root.Flags())
	// Separate command parsing failures (which may quote secret arguments)
	// from sanitized application errors already reported through runtimeLogs.
	var result error
	root.Run = func(cmd *cobra.Command, _ []string) {
		c, err := config.Load(cmd.Flags(), configDir)
		if err != nil {
			result = logs.failure(err.Error())
			return
		}
		result = withServerLogs(ctx, c, logs, func(serverLogs runtimeLogs) error {
			return runServer(ctx, c, serverLogs, listen, open)
		})
	}
	owner := &cobra.Command{Use: "owner", Short: "Manage hosted owner access", Run: func(*cobra.Command, []string) {
		result = logs.failure("usage: finplan owner suspend|enable GOOGLE_SUBJECT")
	}}
	for _, op := range []string{"suspend", "enable"} {
		owner.AddCommand(&cobra.Command{Use: op + " GOOGLE_SUBJECT", Args: cobra.ExactArgs(1), Run: func(cmd *cobra.Command, args []string) {
			if strings.TrimSpace(args[0]) == "" {
				result = logs.failure("Google subject must be nonempty")
				return
			}
			d, err := config.LoadDatabase(cmd.Flags())
			if err != nil {
				result = logs.failure(err.Error())
				return
			}
			result = manageOwner(ctx, op, args[0], d, logs)
		}})
	}
	root.AddCommand(owner)
	if err := root.ExecuteContext(ctx); err != nil {
		return logs.failure("invalid command or flags, see finplan --help")
	}
	return result
}

func runServer(ctx context.Context, cfg config.Config, logs runtimeLogs, listen func(string, string) (net.Listener, error), open databaseOpener) error {
	c, auth := cfg.Server, cfg.Auth
	if auth.Origin == nil && !net.ParseIP(c.Bind).IsLoopback() {
		logs.err.Warn("anyone who can reach this listener can read and change the shared local account", "bind", c.Bind)
	}
	store, label, err := open(cfg.Database)
	if err != nil {
		return logs.failure(err.Error())
	}
	defer logs.closeResource(store, "database")
	ln, err := listen("tcp4", net.JoinHostPort(c.Bind, strconv.Itoa(c.Port)))
	if err != nil {
		return logs.failure("cannot bind listener")
	}
	defer func() { _ = ln.Close() }() // Serve owns the listener. Cover early returns before Serve.
	var handler http.Handler
	if auth.Origin != nil {
		handler, err = hosted(ctx, auth, store.WithLimits(cfg.Limits), logs.err.Warn)
		if err != nil {
			return logs.failure("cannot initialize Google sign-in, check provider availability and configuration")
		}
	} else {
		handler = web.NewWithOrigin(store, ln.Addr().(*net.TCPAddr).Port, c.PublicURL)
	}
	srv := &http.Server{
		ErrorLog:          log.New(serverDiagnostics{logs.err}, "", 0),
		Handler:           logs.logServerErrors(handler),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	if c.PublicURL == "" {
		c.PublicURL = "http://" + ln.Addr().String()
	}
	logs.out.Info("listening", "address", ln.Addr().String(), "url", c.PublicURL+"/", "database", label)
	return logs.finish(serve(ctx, srv, ln))
}

func serve(ctx context.Context, srv *http.Server, ln net.Listener) error {
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		// Shutdown begins after the signal context has been canceled.
		timeout, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		return srv.Shutdown(timeout)
	}
}
