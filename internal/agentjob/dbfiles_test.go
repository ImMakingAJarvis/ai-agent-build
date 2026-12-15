package agentjob

// Card pgq-8: the coordination files (dbFiles) round-trip through the
// store's WriteFile/ReadFile seam — every one of them, atomically — and
// the seam refuses ids and names that would leave the job's directory.
import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDbFilesRoundTrip(t *testing.T) {
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	s := newStore(t)
	ingest(t, s, Spec{ID: "db1", Title: "db", Priority: 1, CreatedAt: time.Now().UTC()})

	for which, name := range dbFiles {
		data := []byte(fmt.Sprintf("payload %d — ✓ %s", which, name))
		if err := s.WriteFile("db1", name, data); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		got, err := s.ReadFile("db1", name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if string(got) != string(data) {
			t.Errorf("%s: got %q, want %q", name, got, data)
		}
		// The seam's path is where the file lands (the CLI's stat/remove
		// and the dedicated accessors use the same one).
		if got := s.DbFile("db1", which); got != s.JobDir("db1")+"/"+name {
			t.Errorf("DbFile(%s) = %q", name, got)
		}
	}

	// A second write replaces, it does not append or tear: the reader sees
	// exactly the new bytes.
	if err := s.WriteFile("db1", dbFiles[DBWake], []byte("wake-v2")); err != nil {
		t.Fatal(err)
	}
	if b, err := s.ReadFile("db1", dbFiles[DBWake]); err != nil || string(b) != "wake-v2" {
		t.Errorf("replace: got %q err=%v, want wake-v2", b, err)
	}

	// Concurrent writers of one coordination file: rename is atomic, so
	// every reader sees exactly one writer's complete payload — never a
	// mix, never an empty file.
	const writers = 20
	var wg sync.WaitGroup
	for n := 0; n < writers; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			payload := strings.Repeat(fmt.Sprint(n%10), 500)
			if err := s.WriteFile("db1", dbFiles[DBWake], []byte(payload)); err != nil {
				t.Error(err)
			}
		}(n)
	}
	wg.Wait()
	b, err := s.ReadFile("db1", dbFiles[DBWake])
	if err != nil {
		t.Fatal(err)
	}
	if len(b) != 500 || strings.Trim(string(b), "0123456789") != "" {
		t.Errorf("concurrent write left %d bytes: %q", len(b), b[:min(40, len(b))])
	}

	// The seam refuses traversal: an id or a name that would land above
	// the job's directory never touches the disk.
	if _, err := s.ReadFile("../db1", dbFiles[DBWake]); !os.IsNotExist(err) {
		t.Errorf("read traversal id: err=%v, want ErrNotExist", err)
	}
	if err := s.WriteFile("../escape", dbFiles[DBWake], []byte("x")); err == nil {
		t.Error("write traversal id: want error")
	}
	if err := s.WriteFile("db1", "../escape", []byte("x")); err == nil {
		t.Error("write traversal name: want error")
	}
	if _, err := os.Stat(s.JobDir("escape")); !os.IsNotExist(err) {
		t.Errorf("traversal write created %v", err)
	}

	// A subpath inside the job dir is allowed (the loop spills op results
	// to ops/<opID>.full).
	if err := s.WriteFile("db1", "ops/op1.full", []byte("spill")); err != nil {
		t.Errorf("subpath write: %v", err)
	}
	if b, err := os.ReadFile(s.JobDir("db1") + "/ops/op1.full"); err != nil || string(b) != "spill" {
		t.Errorf("subpath read: %q err=%v", b, err)
	}
}
