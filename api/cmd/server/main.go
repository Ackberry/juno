package main

import (
	"encoding/json"
	"log"
	"net/http"

	"github.com/Ackberry/juno/api/internal/config"
)

func healthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})

}

func main() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", healthz)

	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	addr := ":" + cfg.Port
	log.Println("listening on port", cfg.Port)
	log.Fatal(http.ListenAndServe(addr, mux))
}
