// Package service contains the process plumbing common to all binaries.
package service

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"
)

func Env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// EnvDuration and EnvInt stop the process on a malformed value: running with a
// silently ignored timeout would be worse.
func EnvDuration(key string, def time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		Fatal("bad duration", errors.New(key+"="+v))
	}
	return d
}

func EnvInt(key string, def int) int {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		Fatal("bad number", errors.New(key+"="+v))
	}
	return n
}

func EnvBool(key string) bool {
	b, _ := strconv.ParseBool(os.Getenv(key))
	return b
}

func Fatal(msg string, err error) {
	slog.Error(msg, "err", err)
	os.Exit(1)
}

// Init configures logging and handles the -health flag, which lets a container
// check itself without needing curl in the image.
func Init(name, defaultAddr string) (addr string) {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)).With("service", name))
	health := flag.Bool("health", false, "query /healthz of the running service and exit")
	flag.Parse()
	addr = Env("ADDR", defaultAddr)
	if *health {
		c := http.Client{Timeout: 2 * time.Second}
		host := addr
		if host[0] == ':' {
			host = "127.0.0.1" + host
		}
		resp, err := c.Get("http://" + host + "/healthz")
		if err != nil || resp.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		os.Exit(0)
	}
	return addr
}

// Run serves until SIGINT or SIGTERM. Background jobs get a context that is
// cancelled at shutdown, and Run waits for them to return.
func Run(addr string, h http.Handler, jobs ...func(context.Context)) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}

	var wg sync.WaitGroup
	for _, job := range jobs {
		wg.Go(func() { job(ctx) })
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if srv.Shutdown(sctx) != nil {
			srv.Close()
		}
	}()
	slog.Info("listening", "addr", addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		Fatal("server stopped", err)
	}
	wg.Wait()
	slog.Info("stopped")
}
