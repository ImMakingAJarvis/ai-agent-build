// Command web-terminal serves a terminal for the box to a browser, phones
// included (specs/web-terminal.md). It has no rights of its own: every shell
// is an SSH login with the password typed on the page.
package main

import (
	"cmp"
	"log"
	"net/http"
	"os"
	"time"

	"golang.org/x/crypto/ssh"
)

func main() {
	keyFile := cmp.Or(os.Getenv("SSH_HOST_KEY_FILE"), "/hostkey.pub")
	b, err := os.ReadFile(keyFile)
	if err != nil {
		log.Fatal(err)
	}
	hostKey, _, _, _, err := ssh.ParseAuthorizedKey(b)
	if err != nil {
		log.Fatalf("%s: %v", keyFile, err)
	}
	s := newServer(cmp.Or(os.Getenv("SSH_ADDR"), "host.docker.internal:22"), hostKey)
	go func() {
		for now := range time.Tick(time.Minute) {
			s.reap(now)
		}
	}()
	srv := &http.Server{
		Addr:              cmp.Or(os.Getenv("LISTEN_ADDR"), ":7444"),
		Handler:           s.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	log.Printf("web-terminal on %s", srv.Addr)
	log.Fatal(srv.ListenAndServeTLS(cmp.Or(os.Getenv("TLS_CERT"), "/certs/voice.crt"), cmp.Or(os.Getenv("TLS_KEY"), "/certs/voice.key")))
}
