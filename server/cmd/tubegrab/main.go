// Command tubegrab is the TubeGrab server: the library, its index, the API and
// the downloads (through the yt-dlp program).
//
//	tubegrab                      serve (TUBEGRAB_PORT, default 8765)
//	tubegrab -index-to FILE       index the library once into FILE and exit (for checks)
//	tubegrab grab …               queue downloads on a server (grab -h)
package main

import (
	"context"
	"database/sql"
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
	"tubegrab/internal/genres"
	"tubegrab/internal/grab"
	"tubegrab/internal/images"
	"tubegrab/internal/index"
	"tubegrab/internal/jobs"
	"tubegrab/internal/lyrics"
	"tubegrab/internal/maintenance"
	"tubegrab/internal/meta"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "grab" {
		st, _ := os.Stdin.Stat()
		os.Exit(grab.Main(os.Args[2:], os.Stdin, st != nil && st.Mode()&os.ModeCharDevice != 0, os.Stdout, os.Stderr))
	}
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
		Changed: func(c meta.Change) { ix.Kick(c) },
		LibBump: bus.LibBump,
	})
	if *indexTo != "" {
		if err := ix.Sync(); err != nil {
			log.Fatalf("indexing: %v", err)
		}
		images.Warm(p, d, func() {})
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go ix.Run(ctx)
	if os.Getenv("TUBEGRAB_HOUSEKEEPING") != "0" { // (off for checks that compare a library before and after)
		go housekeeping(ctx, p, d, bus, ix)
	}
	dl := jobs.New(p, bus)
	dl.Ready, dl.DB = ix.Ready, d
	dl.Idle = func() { tidy(p, d, bus, ix) }
	go dl.Publish(ctx.Done())
	s := api.New(p, d, bus)
	s.Ready = ix.Ready
	s.Flush = func() { ix.Flush(8 * time.Second) }
	s.Downloads, s.Jobs, s.Busy = dl, dl.Payload, dl.Busy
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

// housekeeping: once the index is built, the start-up work: older layouts,
// tidying, captions, chapters, lyrics and genres not fetched yet, then
// thumbnail colours.
func housekeeping(ctx context.Context, p *config.Paths, d *sql.DB, bus *events.Bus, ix *index.Indexer) {
	select {
	case <-ix.ReadyChan():
	case <-ctx.Done():
		return
	}
	maintenance.MigrateLegacy(p)
	maintenance.TidyMusic(p)
	maintenance.BackfillExtras(p)
	lyrics.Backfill(p)
	ix.Flush(time.Minute) // (genres are looked up for the albums the index lists)
	genres.Backfill(p, d)
	images.Warm(p, d, bus.LibBump)
}

// tidy: after the last download, the music library is tidied and new albums'
// genres looked up, then thumbnails warmed.
func tidy(p *config.Paths, d *sql.DB, bus *events.Bus, ix *index.Indexer) {
	if os.Getenv("TUBEGRAB_HOUSEKEEPING") == "0" {
		return
	}
	maintenance.TidyMusic(p)
	ix.Flush(time.Minute)
	genres.Backfill(p, d)
	images.Warm(p, d, bus.LibBump)
}
