// Dashboard: web UI for monitoring the JARVIS job queue.
package main

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/dashboard"
)

func main() {
	srv, err := dashboard.New()
	if err != nil {
		// No broker is configured: print the resolver's message as it
		// came, do not wrap it (JDB t6).
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	// Persistent RabbitMQ connection for queue peeks and dead letters
	// (EVB-10). A down broker must not kill the dashboard — the affected
	// sections just show an error until it is back.
	if err := srv.StartRabbitMQ(); err != nil {
		log.Printf("dashboard: rabbitmq: %v (queue peeks and dead letters disabled)", err)
	}

	// Graceful shutdown on SIGINT/SIGTERM.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		log.Println("dashboard: shutting down")
		srv.CloseRabbitMQ()
		os.Exit(0)
	}()

	if err := srv.Serve(); err != nil {
		log.Fatalf("dashboard: %v", err)
	}
}
