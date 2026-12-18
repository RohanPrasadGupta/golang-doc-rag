package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/RohanPrasadGupta/golang-doc-rag/internal/config"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/database"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/server"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/storage"
	"github.com/RohanPrasadGupta/golang-doc-rag/internal/vectordb"
)

func main() {
	config.LoadConfig()

	store, err := storage.NewS3Storage()
	if err != nil {
		log.Fatal("failed to create S3 storage:", err)
	}

	vectorStore, err := vectordb.NewPinecone(context.Background())
	if err != nil {
		log.Fatal("failed to connect to Pinecone: ", err)
	}

	postgresDB, err := database.NewPostgres(context.Background())
	if err != nil {
		log.Fatal("failed to connect to Postgres: ", err)
	}

	srv := server.NewServer(store, vectorStore, postgresDB)

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	httpServer := &http.Server{
		Addr:         ":" + port,
		Handler:      srv,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 2 * time.Minute,
		IdleTimeout:  60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("server starting on port %s", port)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down server...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown error: %v", err)
	}

	log.Println("waiting for background ingest jobs to finish...")
	srv.WaitForBackgroundJobs()
	log.Println("shutdown complete")
}
