// The upstream fixture has its own listener and durable receipts. It does
// not import the service bootstrap or load any Relay/S3 credentials.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"relay/db"
	"relay/internal/config"
	"relay/internal/lifecycle"
	"relay/internal/pokoodata"
	"relay/internal/provider/pokoo"
	"relay/internal/provider/starcreate"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ports, err := config.LocalTopology()
	if err != nil {
		log.Fatal(err)
	}
	video, err := os.ReadFile("backend/testdata/mock.mp4")
	if err != nil {
		log.Fatal(err)
	}
	picture, err := os.ReadFile("backend/testdata/3.jpg")
	if err != nil {
		log.Fatal(err)
	}
	if os.Getenv("RELAY_MULTI_LAB") == "1" {
		if err := serveStation(ctx, ports, video, picture); err != nil {
			log.Fatal(err)
		}
		return
	}
	mock, err := starcreate.PersistentMock(db.Asset("catalog.json"), video, picture, filepath.Join(".run", "starcreate-mock"))
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", lifecycle.Health("mock", ""))
	// The local fixtures have distinct protocols, credentials and routes.
	pk, err := pokoo.PersistentMock(pokoodata.Catalog, video, filepath.Join(".run", "pokoo-receipts"), pokoodata.LocalKey())
	if err != nil {
		log.Fatal(err)
	}
	mux.Handle("/v1/", pk)
	mux.Handle("/", mock)
	if err := lifecycle.Serve(ctx, ports.Bind(ports.Mock), mux); err != nil {
		log.Fatal(err)
	}
}
