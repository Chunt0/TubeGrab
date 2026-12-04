// Command tubegrab is the TubeGrab server: the library, its index and the API.
// Downloads run in Python worker processes (python -m tubegrab.worker).
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"tubegrab/internal/api"
	"tubegrab/internal/config"
	"tubegrab/internal/db"
	"tubegrab/internal/events"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("[tubegrab] ")
	p, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	d, err := db.Open(p.DB)
	if err != nil {
		log.Fatal(err)
	}
	defer d.Close()
	if err := db.Init(d, p); err != nil {
		log.Fatalf("library index: %v", err)
	}
	srv := &http.Server{Addr: config.Addr(), Handler: api.New(p, d, events.New()), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		<-ctx.Done()
		shut, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shut)
	}()
	log.Printf("serving on %s, library at %s", srv.Addr, p.Downloads)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
