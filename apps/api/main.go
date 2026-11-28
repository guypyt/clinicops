package main

import (
	"encoding/json"
	"log"
	"net/http"
)

type healthResponse struct {
	Status string `json:"status"`
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	// TODO: Set Content-Type
	w.Header().Set("Content-Type", "application/json")

	// TODO: Set HTTP Status Code
	w.WriteHeader(http.StatusOK)

	// TODO: Write JSON Response
	_ = json.NewEncoder(w).Encode(healthResponse{Status: "ok"})
}

func newRouter() *http.ServeMux {
	// TODO 1: Create a ServeMux
	mux := http.NewServeMux()

	// TODO 2: Register GET /healthz
	mux.HandleFunc("GET /healthz", healthHandler)

	return mux
}

func main() {
	mux := newRouter()

	// TODO 3: Start HTTP Server on port 8080
	log.Println("starting HTTP server on :8080")
	if err := http.ListenAndServe(":8080", mux); err != nil {
		// TODO 4: Handle server error
		log.Fatalf("HTTP server failed: %v", err)
	}
}
