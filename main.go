// Neocortex: a local, encrypted notes and slides organiser for students.
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"notekeeper/internal/server"
	"notekeeper/internal/store"
	"notekeeper/web"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "listen address (keep it on loopback)")
	dataDir := flag.String("data", "data", "directory for encrypted data")
	flag.Parse()

	if host, _, err := net.SplitHostPort(*addr); err == nil {
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			log.Printf("WARNING: listening on %s exposes the app to your network", *addr)
		}
	}

	st, err := store.New(*dataDir)
	if err != nil {
		log.Fatalf("open data dir: %v", err)
	}
	srv := &http.Server{
		Addr:              *addr,
		Handler:           server.New(st, web.Files()).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute, // large slide uploads
		WriteTimeout:      5 * time.Minute,
		IdleTimeout:       2 * time.Minute,
	}

	go func() {
		log.Printf("Neocortex running at http://%s  (data: %s)", *addr, *dataDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(ctx)
}
