package main

import (
	"fmt"
	"intership"
	"intership/internal/config"
	"intership/internal/database"
	"intership/internal/repository"
	"intership/internal/service"
	"intership/pkg/api"
	"log"
	"net/http"
)

func main() {
	cfg := config.Load()

	db, err := database.NewDB(cfg.DB.DSN())
	if err != nil {
		log.Fatal(err)
	}

	repo := repository.NewRepository(db)
	server := service.NewServer(repo)
	strictHandler := api.NewStrictHandler(server, nil)

	mux := http.NewServeMux()
	mux.HandleFunc("/swagger", func(w http.ResponseWriter, r *http.Request) {
		data, err := intership.Assets.ReadFile("web/swagger.html")
		if err != nil {
			http.Error(w, "Swagger UI not found", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(data)
	})
	mux.HandleFunc("/openapi.yml", func(w http.ResponseWriter, r *http.Request) {
		data, err := intership.Assets.ReadFile("api/openapi.yml")
		if err != nil {
			http.Error(w, "OpenAPI Spec not found", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-yaml")
		_, _ = w.Write(data)
	})

	h := api.HandlerFromMux(strictHandler, mux)

	s := &http.Server{
		Handler: h,
		Addr:    fmt.Sprintf(":%s", cfg.Port),
	}

	log.Fatal(s.ListenAndServe())
}
