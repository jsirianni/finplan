// Finplan serves an offline financial planner on the IPv4 loopback interface.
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
	f := flag.NewFlagSet("finplan", flag.ContinueOnError)
	f.SetOutput(output)
	port := f.Int("port", 8080, "local port (0 for an available port)")
	db := f.String("db", "", "database file (default: user config directory/finplan/finplan.db)")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if f.NArg() != 0 || *port < 0 || *port > 65535 {
		return errors.New("usage: finplan [--port 0-65535] [--db path]")
	}
	if *db == "" {
		root, err := configDir()
		if err != nil {
			return err
		}
		*db = filepath.Join(root, "finplan", "finplan.db")
	}
	if err := os.MkdirAll(filepath.Dir(*db), 0700); err != nil {
		return err
	}
	store, err := storage.Open(*db)
	if err != nil {
		return err
	}
	defer store.Close()
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(*port))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: web.New(store, ln.Addr().(*net.TCPAddr).Port),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	fmt.Fprintf(output, "Finplan is ready at http://%s/\nDatabase: %s\nPress Ctrl+C to stop.\n", ln.Addr(), *db)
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
