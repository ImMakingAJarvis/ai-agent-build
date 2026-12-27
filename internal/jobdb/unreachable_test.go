// unreachable_test.go — the connection-failure contract (card
// jobs-show-list-json): a DSN that parses but does not answer is an
// *UnreachableError whose message is the stable one line the CLI prints
// — "jobdb: cannot reach postgres at <host:port>" — and whose Unwrap
// keeps the dial failure for logs. No server needed: port 1 refuses.
package jobdb

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestOpenUnreachableMessage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, err := Open(ctx, "postgres://jobdb@127.0.0.1:1/nodb?sslmode=disable")
	if err == nil {
		t.Fatal("Open to a refused port: want an error, got nil")
	}
	var unreach *UnreachableError
	if !errors.As(err, &unreach) {
		t.Fatalf("error is %T (%v), want *UnreachableError", err, err)
	}
	want := "jobdb: cannot reach postgres at 127.0.0.1:1"
	if unreach.Error() != want {
		t.Errorf("Error() = %q, want %q", unreach.Error(), want)
	}
	if unreach.Err == nil {
		t.Error("UnreachableError lost the underlying dial error")
	}
	if !errors.Is(err, unreach.Err) {
		t.Error("Unwrap does not chain to the dial error")
	}
	// The printed line stays one line even though a cause is wrapped.
	if strings.Contains(unreach.Error(), "\n") {
		t.Errorf("Error() is not one line: %q", unreach.Error())
	}
}