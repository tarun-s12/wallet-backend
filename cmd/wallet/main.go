package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"example.com/wallet/internal/httpapi"
	"example.com/wallet/internal/sqlite"
	"example.com/wallet/internal/wallet"
)

func main() {
	dbPath := flag.String("db", "wallet.db", "SQLite database file")
	addr := flag.String("addr", ":8080", "HTTP listen address")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	store, err := sqlite.Open(ctx, *dbPath)
	if err != nil { log.Fatal(err) }
	defer store.Close()

	server := &http.Server{Addr: *addr, Handler: httpapi.New(wallet.NewService(store)), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()
	log.Printf("wallet listening on %s (database %s)", *addr, *dbPath)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed { log.Fatal(err) }
}
