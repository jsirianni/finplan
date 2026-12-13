// Finplan serves a financial planner on IPv4.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"time"

	"finplan/internal/storage"
	"finplan/internal/web"
)

var exit = os.Exit

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, os.UserConfigDir); err != nil {
		slog.Error("Finplan stopped", "error", err)
		exit(1)
	}
}

func run(ctx context.Context, args []string, output io.Writer, configDir func() (string, error)) error {
	return start(ctx, args, output, configDir, net.Listen)
}

func start(ctx context.Context, args []string, output io.Writer, configDir func() (string, error), listen func(string, string) (net.Listener, error)) error {
	c, err := parseConfig(args, output, os.Getenv, configDir)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	auth, err := parseAuth(os.LookupEnv)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.db), 0700); err != nil {
		return errors.New("cannot create SQLite directory, check FINPLAN_DB_PATH and permissions")
	}
	store, err := storage.Open(c.db)
	if err != nil {
		return errors.New("cannot open SQLite database, check FINPLAN_DB_PATH and permissions")
	}
	defer store.Close()
	ln, err := listen("tcp4", net.JoinHostPort(c.bind, strconv.Itoa(c.port)))
	if err != nil {
		return err
	}
	defer ln.Close()
	var handler http.Handler
	if auth.origin != nil {
		handler, err = auth.hosted(ctx, store)
		if err != nil {
			return err
		}
	} else {
		handler = web.NewWithOrigin(store, ln.Addr().(*net.TCPAddr).Port, c.publicURL)
	}
	srv := &http.Server{Handler: handler,
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	if c.publicURL == "" {
		c.publicURL = "http://" + ln.Addr().String()
	}
	fmt.Fprintf(output, "Finplan is ready at %s/\nPress Ctrl+C to stop.\n", c.publicURL)
	return serve(ctx, srv, ln)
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
