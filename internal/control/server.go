package control

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// ErrConflict marks a request that the current phase does not allow.
var ErrConflict = errors.New("not possible now")

// Service is what a controller offers to commands.
type Service interface {
	Status(ctx context.Context, live bool) Cluster
	CreateClient(ctx context.Context, request ClientRequest) error
	Connection(ctx context.Context, name string) (Connection, error)
	AdminConnection(ctx context.Context) (Connection, error)
	// Down starts the removal and returns without waiting for it.
	Down(ctx context.Context) error
}

// NewServer serves the cluster with the given ID.
func NewServer(id string, service Service) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		reply(w, service.Status(r.Context(), r.URL.Query().Get("live") == "true"), nil)
	})
	mux.HandleFunc("POST /clients", func(w http.ResponseWriter, r *http.Request) {
		var request ClientRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, struct{}{}, service.CreateClient(r.Context(), request))
	})
	mux.HandleFunc("GET /connection", func(w http.ResponseWriter, r *http.Request) {
		connection, err := service.Connection(r.Context(), r.URL.Query().Get("client"))
		reply(w, connection, err)
	})
	mux.HandleFunc("GET /connection/admin", func(w http.ResponseWriter, r *http.Request) {
		connection, err := service.AdminConnection(r.Context())
		reply(w, connection, err)
	})
	mux.HandleFunc("POST /down", func(w http.ResponseWriter, r *http.Request) {
		reply(w, struct{}{}, service.Down(r.Context()))
	})
	return &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get(ClusterIDHeader) != id {
				reply(w, nil, errors.Join(ErrConflict, errors.New("the name now belongs to another cluster")))
				return
			}
			mux.ServeHTTP(w, r)
		}),
	}
}

func reply(w http.ResponseWriter, value any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, ErrConflict) {
			status = http.StatusConflict
		}
		w.WriteHeader(status)
		value = errorReply{Error: err.Error()}
	}
	// A failed write means that the command has gone.
	_ = json.NewEncoder(w).Encode(value)
}
