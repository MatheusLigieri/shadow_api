// Command mockapi is a small mock HTTP API used as a target for Shadow API
// runs. It serves two listeners (side A and side B) from one process; the
// X-Mock-Scenario request header selects how side B differs from side A.
//
// See documentation/mock-api.md.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	addrA := flag.String("addr-a", envOr("MOCK_ADDR_A", ":9001"), "listen address for side A (env MOCK_ADDR_A)")
	addrB := flag.String("addr-b", envOr("MOCK_ADDR_B", ":9002"), "listen address for side B (env MOCK_ADDR_B)")
	flag.Parse()

	logger := log.New(os.Stdout, "mockapi ", log.LstdFlags|log.Lmicroseconds)

	servers := []*http.Server{
		{Addr: *addrA, Handler: newHandler(newListener("A"), logger), ReadHeaderTimeout: 10 * time.Second},
		{Addr: *addrB, Handler: newHandler(newListener("B"), logger), ReadHeaderTimeout: 10 * time.Second},
	}

	errCh := make(chan error, len(servers))
	var wg sync.WaitGroup
	for i, srv := range servers {
		wg.Add(1)
		go func(name string, srv *http.Server) {
			defer wg.Done()
			logger.Printf("listener %s on %s", name, srv.Addr)
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}([]string{"A", "B"}[i], srv)
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	exitCode := 0
	select {
	case sig := <-stop:
		logger.Printf("received %s, shutting down", sig)
	case err := <-errCh:
		logger.Printf("server error: %v", err)
		exitCode = 1
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, srv := range servers {
		_ = srv.Shutdown(ctx)
	}
	wg.Wait()
	os.Exit(exitCode)
}
