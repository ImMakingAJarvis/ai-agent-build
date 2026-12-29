package superagent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

type fakeInboxSource struct {
	name  string
	lines []string
	err   error
	block bool
}

func (f fakeInboxSource) Name() string { return f.name }

func (f fakeInboxSource) Drain(ctx context.Context) ([]string, error) {
	if f.block {
		<-ctx.Done()
		return f.lines, f.err
	}
	return f.lines, f.err
}

func TestInboxDrain(t *testing.T) {
	t.Run("merge in source order", func(t *testing.T) {
		inbox := &Inbox{Sources: []Source{
			fakeInboxSource{name: "mailbox", lines: []string{"a", "b"}},
			fakeInboxSource{name: "board", lines: []string{"c"}},
		}}
		got := inbox.Drain(context.Background())
		want := []string{"[mailbox] a", "[mailbox] b", "[board] c"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Drain() = %#v, want %#v", got, want)
		}
	})

	t.Run("skip a failed source", func(t *testing.T) {
		inbox := &Inbox{Sources: []Source{
			fakeInboxSource{name: "mailbox", err: errors.New("broker unavailable")},
			fakeInboxSource{name: "board", lines: []string{"c"}},
		}}
		got := inbox.Drain(context.Background())
		want := []string{"[board] c"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Drain() = %#v, want %#v", got, want)
		}
	})

	t.Run("empty sources return nil", func(t *testing.T) {
		inbox := &Inbox{Sources: []Source{
			fakeInboxSource{name: "mailbox"},
			fakeInboxSource{name: "board"},
		}}
		if got := inbox.Drain(context.Background()); got != nil {
			t.Fatalf("Drain() = %#v, want nil", got)
		}
	})

	t.Run("truncate merged output", func(t *testing.T) {
		inbox := &Inbox{Sources: []Source{
			fakeInboxSource{name: "mailbox", lines: []string{strings.Repeat("x", 10000)}},
		}}
		got := inbox.Drain(context.Background())
		joined := strings.Join(got, "\n")
		if len(joined) > maxOutput {
			t.Fatalf("Drain() returned %d chars, cap is %d", len(joined), maxOutput)
		}
		if !strings.Contains(joined, "truncated") {
			t.Fatalf("Drain() did not contain truncation marker: %q", joined)
		}
	})

	t.Run("skip a source past its deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		inbox := &Inbox{Sources: []Source{
			fakeInboxSource{name: "mailbox", lines: []string{"late"}, block: true},
		}}
		start := time.Now()
		got := inbox.Drain(ctx)
		if got != nil {
			t.Fatalf("Drain() = %#v, want nil", got)
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("Drain() took %s; source deadline was not respected", elapsed)
		}
	})
}

func TestMailboxSourceDrain(t *testing.T) {
	dir := t.TempDir()
	writeScript := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0755); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
		return path
	}

	t.Run("return non-blank lines", func(t *testing.T) {
		bin := writeScript("lines", "#!/bin/sh\nprintf 'first\\n\\nsecond\\n'\n")
		got, err := (mailboxSource{Identity: "brain", Bin: bin, N: 2}).Drain(context.Background())
		if err != nil {
			t.Fatalf("Drain() error = %v", err)
		}
		want := []string{"first", "second"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Drain() = %#v, want %#v", got, want)
		}
	})

	t.Run("empty queue marker returns nil", func(t *testing.T) {
		empty := queue.MailboxQueueName("brain") + ": empty"
		bin := writeScript("empty", "#!/bin/sh\nprintf '%s\\n' '"+empty+"'\n")
		got, err := (mailboxSource{Identity: "brain", Bin: bin}).Drain(context.Background())
		if err != nil || got != nil {
			t.Fatalf("Drain() = %#v, %v; want nil, nil", got, err)
		}
	})

	t.Run("command failure returns nil without error", func(t *testing.T) {
		bin := writeScript("failure", "#!/bin/sh\necho failure\nexit 1\n")
		got, err := (mailboxSource{Identity: "brain", Bin: bin}).Drain(context.Background())
		if err != nil || got != nil {
			t.Fatalf("Drain() = %#v, %v; want nil, nil", got, err)
		}
	})
}
