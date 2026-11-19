// Package health serves the liveness endpoint used by the container healthcheck.
package health

import "net/http"

// Handler serves GET /healthz with 200 {"status":"ok"}.
func Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}` + "\n"))
	})
	return mux
}
