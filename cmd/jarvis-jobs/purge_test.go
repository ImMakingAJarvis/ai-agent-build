package main

// purge (card pgq-21, card jobs-purge-cmd) — the files-mode behaviour and
// the guard: an accidental `purge <real job>` must refuse with exit 1 and
// touch nothing, while an e2e-tagged job purges on its own. The db-mode path
// (jobs / job_files / job_runs / pending job_outbox rows + the job_events
// tombstone) needs a Postgres schema and is covered by jobdb's own tests;
// here what matters is that nothing is deleted by mistake and that a purged
// folder comes back.

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// purgeStore is a store in files mode: no database, so the folder is the
// whole job and purge archives it.
func purgeStore(t *testing.T) *agentjob.Store {
	t.Helper()
	s, err := agentjob.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	// A purged folder is sealed 0444 (no write, no execute): unseal it before
	// the temp dir is removed, or the cleanup cannot delete it.
	t.Cleanup(func() {
		filepath.WalkDir(s.Dir(), func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	if m := s.Mode(); m != agentjob.ModeFiles {
		t.Fatalf("test store mode = %q, want files", m)
	}
	return s
}

func addJob(t *testing.T, s *agentjob.Store, id string, tags ...string) {
	t.Helper()
	args := []string{"-id", id, "-title", "T " + id, "-driver", "local"}
	if len(tags) > 0 {
		args = append(args, "-tags", strings.Join(tags, ","))
	}
	if err := cmdAdd(s, args, strings.NewReader("do it")); err != nil {
		t.Fatal(err)
	}
}

// TestPurgeRefusesUntagged: the card's refusal — exit 1, the exact message,
// and the job left exactly as it was.
func TestPurgeRefusesUntagged(t *testing.T) {
	s := purgeStore(t)
	addJob(t, s, "real-job")

	var buf bytes.Buffer
	err := cmdPurge(s, []string{"real-job"}, &buf)

	var refused *purgeRefused
	if !errors.As(err, &refused) {
		t.Fatalf("purge of an untagged job: want a refusal, got %v", err)
	}
	if got := refused.Error(); got != "purge refused: job is not tagged e2e (use -force)" {
		t.Fatalf("refusal message = %q", got)
	}
	if purgeRefusedCode != 1 {
		t.Fatalf("refusal exit code = %d, want 1", purgeRefusedCode)
	}
	if buf.Len() != 0 {
		t.Fatalf("a refused purge printed %q", buf.String())
	}
	if _, err := os.Stat(s.JobDir("real-job")); err != nil {
		t.Fatalf("refused purge must not touch the folder: %v", err)
	}
	if _, err := s.Get("real-job"); err != nil {
		t.Fatalf("refused purge must keep the job: %v", err)
	}
	// Nothing was archived either.
	if _, err := os.Stat(s.JobDir("real-job.purged")); !os.IsNotExist(err) {
		t.Fatalf("refused purge archived the folder: %v", err)
	}
}

// TestPurgeForce: -force purges a job that carries no e2e tag.
func TestPurgeForce(t *testing.T) {
	s := purgeStore(t)
	addJob(t, s, "real-job")

	var buf bytes.Buffer
	if err := cmdPurge(s, []string{"-force", "real-job"}, &buf); err != nil {
		t.Fatalf("forced purge: %v", err)
	}
	if _, err := s.Get("real-job"); err == nil {
		t.Fatal("forced purge left the job readable")
	}
	out := buf.String()
	if !strings.Contains(out, "real-job") {
		t.Fatalf("purge did not name the job: %q", out)
	}
}

// TestPurgeE2ETag: an e2e-tagged job purges without -force.
func TestPurgeE2ETag(t *testing.T) {
	s := purgeStore(t)
	addJob(t, s, "e2e-1", "e2e")

	var buf bytes.Buffer
	if err := cmdPurge(s, []string{"e2e-1"}, &buf); err != nil {
		t.Fatalf("e2e purge: %v", err)
	}
	if _, err := s.Get("e2e-1"); err == nil {
		t.Fatal("e2e purge left the job readable")
	}
}

// TestPurgeArchivesFolder: in files and dbonly modes the folder is renamed to
// <id>.purged and sealed 0444, not deleted — a mistaken purge is recoverable.
func TestPurgeArchivesFolder(t *testing.T) {
	s := purgeStore(t)
	addJob(t, s, "e2e-2", "e2e")
	dir := s.JobDir("e2e-2")

	var buf bytes.Buffer
	if err := cmdPurge(s, []string{"e2e-2"}, &buf); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("original folder still there: %v", err)
	}
	archived := s.JobDir("e2e-2.purged")
	fi, err := os.Stat(archived)
	if err != nil {
		t.Fatalf("archived folder missing: %v", err)
	}
	if !fi.IsDir() {
		t.Fatal("archive is not a directory")
	}
	if perm := fi.Mode().Perm(); perm != 0o444 {
		t.Fatalf("archive mode = %04o, want 0444", perm)
	}
	// The record is still there under the new name. 0444 has no execute bit,
	// so the contents are reached only after chmod 755 — that is the restore.
	entries, err := os.ReadDir(filepath.Join(s.Dir(), "jobs"))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Contains(names, "e2e-2.purged") {
		t.Fatalf("jobs dir = %v, want the archive in it", names)
	}
	out := buf.String()
	if !strings.Contains(out, archived) || !strings.Contains(out, "0444") {
		t.Fatalf("purge did not report the archive: %q", out)
	}
}

// TestPurgeMissingJob: a purge of an id that does not exist is an error, not
// a silent success.
func TestPurgeMissingJob(t *testing.T) {
	s := purgeStore(t)
	var buf bytes.Buffer
	if err := cmdPurge(s, []string{"no-such-job"}, &buf); err == nil {
		t.Fatal("purge of a missing job should fail")
	}
}

// TestPurgeUsage: no id, or two, is a usage error.
func TestPurgeUsage(t *testing.T) {
	s := purgeStore(t)
	var buf bytes.Buffer
	if err := cmdPurge(s, nil, &buf); err == nil {
		t.Fatal("purge with no id should fail")
	}
	if err := cmdPurge(s, []string{"a", "b"}, &buf); err == nil {
		t.Fatal("purge with two ids should fail")
	}
}
