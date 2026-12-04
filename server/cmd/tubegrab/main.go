// Command tubegrab is the TubeGrab server: the library, its index and the API.
// Downloads run in Python worker processes (python -m tubegrab.worker).
//
//	tubegrab                      serve (TUBEGRAB_PORT, default 8765)
//	tubegrab -index-to FILE       index the library once into FILE and exit (for checks)
package main

import (
	"context"
	"errors"
	"flag"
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
	"tubegrab/internal/index"
	"tubegrab/internal/meta"
)

func main() {
	log.SetFlags(0)
	log.SetPrefix("[tubegrab] ")
	indexTo := flag.String("index-to", "", "index the library once into this database file and exit")
	flag.Parse()
	p, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	if *indexTo != "" {
		p.DB = *indexTo
	}
	d, err := db.Open(p.DB)
	if err != nil {
		log.Fatal(err)
	}
	defer d.Close()
	if err := db.Init(d, p); err != nil {
		log.Fatalf("library index: %v", err)
	}
	bus := events.New()
	ix := index.New(p, d, bus)
	meta.SetHooks(meta.Hooks{
		Changed: func(names, dirs []string) { ix.Kick(index.Change{Walk: true, Names: names, Dirs: dirs}) },
		LibBump: bus.LibBump,
	})
	if *indexTo != "" {
		if err := ix.Sync(); err != nil {
			log.Fatalf("indexing: %v", err)
		}
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go ix.Run(ctx)
	s := api.New(p, d, bus)
	s.Ready = ix.Ready
	s.Flush = func() { ix.Flush(8 * time.Second) }
	srv := &http.Server{Addr: config.Addr(), Handler: s, ReadHeaderTimeout: 10 * time.Second}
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
