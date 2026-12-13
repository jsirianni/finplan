// Finplan serves a financial planner on IPv4.
package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"finplan/internal/storage"
	"finplan/internal/web"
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

type databaseOpener func(string) (*storage.Store, string, error)

func startWithDatabase(ctx context.Context, args []string, output, diagnostics io.Writer, configDir func() (string, error), listen func(string, string) (net.Listener, error), open databaseOpener) error {
	logs := newLogs(output, diagnostics)
	if len(args) > 0 && args[0] == "owner" {
		return manageOwner(ctx, args[1:], logs)
	}
	c, err := parseConfig(args, output, os.Getenv, configDir)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return logs.failure(err.Error())
	}
	auth, err := parseAuth(os.LookupEnv)
	if err != nil {
		return logs.failure(err.Error())
	}
	if auth.origin == nil && !net.ParseIP(c.bind).IsLoopback() {
		if os.Getenv("FINPLAN_AUTH_MODE") != "local" {
			return logs.failure("network listeners require FINPLAN_AUTH_MODE=google or explicit FINPLAN_AUTH_MODE=local to share one unauthenticated account")
		}
		logs.err.Warn("anyone who can reach this listener can read and change the shared local account", "bind", c.bind)
	}
	logs.out.Info("starting")
	store, label, err := open(c.db)
	if err != nil {
		return logs.failure(err.Error())
	}
	defer store.Close()
	ln, err := listen("tcp4", net.JoinHostPort(c.bind, strconv.Itoa(c.port)))
	if err != nil {
		return logs.failure("cannot bind listener")
	}
	defer ln.Close()
	var handler http.Handler
	if auth.origin != nil {
		limits, err := hostedLimits(os.LookupEnv)
		if err != nil {
			return logs.failure(err.Error())
		}
		handler, err = auth.hosted(ctx, store.WithLimits(limits))
		if err != nil {
			return logs.failure("cannot initialize Google sign-in, check provider availability and configuration")
		}
	} else {
		handler = web.NewWithOrigin(store, ln.Addr().(*net.TCPAddr).Port, c.publicURL)
	}
	srv := &http.Server{
		ErrorLog:          log.New(serverDiagnostics{logs.err}, "", 0),
		Handler:           logs.logServerErrors(handler),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	if c.publicURL == "" {
		c.publicURL = "http://" + ln.Addr().String()
	}
	logs.out.Info("listening", "address", ln.Addr().String(), "url", c.publicURL+"/", "database", label)
	return logs.finish(serve(ctx, srv, ln))
}

func serve(ctx context.Context, srv *http.Server, ln net.Listener) error {
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(timeout)
	}
}
