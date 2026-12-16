package jobdb_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobdb/jobdbtest"
)

// The row-level seam (card pgq-9): UpsertJob, InsertJobIfMissing,
// AppendEvent, AddOutbox, PutFile/GetFile, PutSetting/GetSetting. These
// tests run against a fresh schema per test (jobdbtest) and skip without
// JARVIS_TEST_PG_DSN.

func row(id string) jobdb.JobRow {
	return jobdb.JobRow{
		ID:       id,
		Spec:     []byte(`{"id":"` + id + `","title":"t"}`),
		State:    []byte(`{"status":"ready"}`),
		Pool:     "brain",
		Grp:      "grp-" + id,
		Affinity: "box",
	}
}

func TestUpsertJobInsertsThenBumpsVersion(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	r := row("job-a")
	r.State = []byte(`{"status":"parked"}`)
	if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
		t.Fatalf("first upsert: %v", err)
	}
	var v int64
	var status string
	if err := pool.QueryRow(ctx, `SELECT version, status FROM jobs WHERE id = 'job-a'`).Scan(&v, &status); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if v != 1 {
		t.Errorf("first insert: version = %d, want 1", v)
	}
	if status != "parked" {
		t.Errorf("generated status = %q, want parked", status)
	}

	// Same id, new documents: the row updates and the version climbs.
	r.State = []byte(`{"status":"ready"}`)
	if err := jobdb.UpsertJob(ctx, pool, r); err != nil {
		t.Fatalf("second upsert: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT version, status FROM jobs WHERE id = 'job-a'`).Scan(&v, &status); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if v != 2 {
		t.Errorf("second upsert: version = %d, want 2", v)
	}
	if status != "ready" {
		t.Errorf("generated status = %q, want ready", status)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM jobs`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Errorf("upsert inserted a second row: count = %d, want 1", n)
	}
}

func TestUpsertJobRejectsEmptyID(t *testing.T) {
	pool := jobdbtest.New(t)
	err := jobdb.UpsertJob(context.Background(), pool, jobdb.JobRow{State: []byte(`{}`)})
	if err == nil {
		t.Fatal("empty ID accepted")
	}
}

func TestInsertJobIfMissing(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	added, err := jobdb.InsertJobIfMissing(ctx, pool, row("job-b"))
	if err != nil || !added {
		t.Fatalf("first insert: added=%v err=%v", added, err)
	}
	// A redelivery must not touch the row: the state stays as it was.
	added, err = jobdb.InsertJobIfMissing(ctx, pool, row("job-b"))
	if err != nil || added {
		t.Fatalf("second insert: added=%v err=%v, want false nil", added, err)
	}
	var v int64
	if err := pool.QueryRow(ctx, `SELECT version FROM jobs WHERE id = 'job-b'`).Scan(&v); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if v != 1 {
		t.Errorf("redelivery bumped the version to %d, want 1", v)
	}
}

func TestAppendEvent(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	e := jobdb.EventRow{
		JobID: "job-c", Event: "claimed",
		FromStatus: "ready", ToStatus: "claimed", Actor: "test",
		Detail: []byte(`{"worker":1}`),
	}
	if err := jobdb.AppendEvent(ctx, pool, e); err != nil {
		t.Fatalf("append: %v", err)
	}
	var event, from, to, actor string
	var detail []byte
	err := pool.QueryRow(ctx,
		`SELECT event, coalesce(from_status,''), coalesce(to_status,''), actor, detail
		   FROM job_events WHERE job_id = 'job-c'`).Scan(&event, &from, &to, &actor, &detail)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if event != "claimed" || from != "ready" || to != "claimed" || actor != "test" {
		t.Errorf("event row = %q/%q->%q by %q", event, from, to, actor)
	}
	// jsonb normalises, so compare semantically.
	var gotMap, wantMap map[string]any
	if err := json.Unmarshal(detail, &gotMap); err != nil {
		t.Fatalf("unmarshal detail: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"worker":1}`), &wantMap); err != nil {
		t.Fatalf("unmarshal want: %v", err)
	}
	if !reflect.DeepEqual(gotMap, wantMap) {
		t.Errorf("detail = %s, want {\"worker\": 1}", detail)
	}
	if err := jobdb.AppendEvent(ctx, pool, jobdb.EventRow{JobID: "job-c", Actor: "x"}); err == nil {
		t.Error("empty event name accepted")
	}
}

func TestAddOutbox(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	if err := jobdb.AddOutbox(ctx, pool, "job-d", "brain.box", "ingested"); err != nil {
		t.Fatalf("add: %v", err)
	}
	var key, reason string
	var pending bool
	err := pool.QueryRow(ctx,
		`SELECT routing_key, reason, published_at IS NULL FROM job_outbox WHERE job_id = 'job-d'`).
		Scan(&key, &reason, &pending)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if key != "brain.box" || reason != "ingested" || !pending {
		t.Errorf("outbox row = %q/%q pending=%v", key, reason, pending)
	}
}

func TestPutGetFile(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	body := []byte("# continuation\nround 1")
	if err := jobdb.PutFile(ctx, pool, "job-e", "continuation.md", body); err != nil {
		t.Fatalf("put: %v", err)
	}
	got, err := jobdb.GetFile(ctx, pool, "job-e", "continuation.md")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if string(got) != string(body) {
		t.Errorf("body = %q, want %q", got, body)
	}
	// Overwrite replaces, not appends.
	if err := jobdb.PutFile(ctx, pool, "job-e", "continuation.md", []byte("v2")); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	got, _ = jobdb.GetFile(ctx, pool, "job-e", "continuation.md")
	if string(got) != "v2" {
		t.Errorf("after overwrite body = %q, want v2", got)
	}
	// A missing file answers (nil, nil).
	got, err = jobdb.GetFile(ctx, pool, "job-e", "wake.json")
	if err != nil || got != nil {
		t.Errorf("missing file: got=%v err=%v, want nil nil", got, err)
	}
}

func TestPutGetSetting(t *testing.T) {
	pool := jobdbtest.New(t)
	ctx := context.Background()

	if err := jobdb.PutSetting(ctx, pool, "jobs_backend", `{"mode":"dual"}`); err != nil {
		t.Fatalf("put: %v", err)
	}
	v, err := jobdb.GetSetting(ctx, pool, "jobs_backend")
	if err != nil || v != `{"mode":"dual"}` {
		t.Fatalf("get: v=%q err=%v", v, err)
	}
	if err := jobdb.PutSetting(ctx, pool, "jobs_backend", `{"mode":"files"}`); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	v, _ = jobdb.GetSetting(ctx, pool, "jobs_backend")
	if v != `{"mode":"files"}` {
		t.Errorf("after overwrite v=%q", v)
	}
	v, err = jobdb.GetSetting(ctx, pool, "no-such-setting")
	if err != nil || v != "" {
		t.Errorf("missing setting: v=%q err=%v, want \"\" nil", v, err)
	}
}
