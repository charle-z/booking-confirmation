package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	port := flag.Int("port", 3000, "localhost port")
	path := flag.String("journal", "bookings.log", "path to a single-writer journal")
	flag.Parse()
	if err := run(*port, *path); err != nil {
		log.Fatal(err)
	}
}

func run(port int, path string) error {
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer listener.Close()
	s, file, err := openJournal(path)
	if err != nil {
		return err
	}
	defer file.Close()

	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	h, stop := newAPI(s, ticker.C)
	defer stop()
	server := &http.Server{
		Handler:        h,
		ReadTimeout:    5 * time.Second,
		WriteTimeout:   10 * time.Second,
		IdleTimeout:    30 * time.Second,
		MaxHeaderBytes: 8192,
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	log.Printf("Listening on http://%s", listener.Addr())
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	select {
	case err := <-result:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		return server.Shutdown(context.Background())
	}
}
