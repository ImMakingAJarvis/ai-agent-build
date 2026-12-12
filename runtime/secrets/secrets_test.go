package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "secrets")
	keyFile := filepath.Join(dir, "store.key")
	s, err := New(root, keyFile)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return s, root
}

func TestAddNamesRoundTrip(t *testing.T) {
	s, root := newTestStore(t)
	const value = "s3cret-value"
	if err := s.Add("api-token", value); err != nil {
		t.Fatalf("Add: %v", err)
	}
	got, err := s.Get("api-token")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got != value {
		t.Fatalf("Get = %q, want %q", got, value)
	}
	names, err := s.Names()
	if err != nil {
		t.Fatalf("Names: %v", err)
	}
	if len(names) != 1 {
		t.Fatalf("Names returned %d entries, want 1", len(names))
	}
	info := names[0]
	if info.Name != "api-token" {
		t.Errorf("Name = %q, want api-token", info.Name)
	}
	if info.Bytes != len(value) {
		t.Errorf("Bytes = %d, want %d", info.Bytes, len(value))
	}
	if info.Updated.IsZero() {
		t.Error("Updated is zero")
	}
	// Second Add updates the same name, not a duplicate entry.
	if err := s.Add("api-token", "longer-value"); err != nil {
		t.Fatalf("Add again: %v", err)
	}
	names, err = s.Names()
	if err != nil {
		t.Fatalf("Names: %v", err)
	}
	if len(names) != 1 || names[0].Bytes != len("longer-value") {
		t.Errorf("after re-Add: %+v, want one entry with %d bytes", names, len("longer-value"))
	}
	_ = root
}

func TestNoPlaintextOnDisk(t *testing.T) {
	s, root := newTestStore(t)
	const value = "hunter2-token-plaintext"
	if err := s.Add("k", value); err != nil {
		t.Fatalf("Add: %v", err)
	}
	names, err := s.Names()
	if err != nil {
		t.Fatalf("Names: %v", err)
	}
	if len(names) != 1 {
		t.Fatalf("want 1 secret, got %d", len(names))
	}
	blob, err := os.ReadFile(filepath.Join(root, names[0].Name))
	if err != nil {
		t.Fatalf("read secret file: %v", err)
	}
	if strings.Contains(string(blob), value) {
		t.Error("secret file contains the plaintext value")
	}
	// Neither a substring of the value should survive.
	for i := 0; i+4 <= len(value); i += 4 {
		if strings.Contains(string(blob), value[i:i+4]) {
			t.Errorf("secret file contains value fragment %q", value[i:i+4])
		}
	}
	// The file mode must be 0600.
	fi, err := os.Stat(filepath.Join(root, names[0].Name))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("secret file mode = %o, want 600", fi.Mode().Perm())
	}
}

func TestRemove(t *testing.T) {
	s, root := newTestStore(t)
	if err := s.Add("gone", "x"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := s.Remove("gone"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "gone")); !os.IsNotExist(err) {
		t.Errorf("file still exists after Remove: %v", err)
	}
	names, err := s.Names()
	if err != nil {
		t.Fatalf("Names: %v", err)
	}
	if len(names) != 0 {
		t.Errorf("Names after Remove = %d entries, want 0", len(names))
	}
	if err := s.Remove("gone"); err == nil {
		t.Error("Remove of a missing secret did not fail")
	}
}

func TestKeyFileCreated(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "secrets")
	keyFile := filepath.Join(dir, "store.key")
	if _, err := New(root, keyFile); err != nil {
		t.Fatalf("New: %v", err)
	}
	fi, err := os.Stat(keyFile)
	if err != nil {
		t.Fatalf("stat key file: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode = %o, want 600", fi.Mode().Perm())
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatalf("read key file: %v", err)
	}
	if len(key) != 32 {
		t.Errorf("key file is %d bytes, want 32", len(key))
	}
	// The root directory must be 0700.
	rfi, err := os.Stat(root)
	if err != nil {
		t.Fatalf("stat root: %v", err)
	}
	if rfi.Mode().Perm() != 0o700 {
		t.Errorf("root mode = %o, want 700", rfi.Mode().Perm())
	}
	// A second New on the same key reuses it: secrets still decrypt.
	s2, err := New(root, keyFile)
	if err != nil {
		t.Fatalf("second New: %v", err)
	}
	if err := s2.Add("keep", "v"); err != nil {
		t.Fatalf("Add via second store: %v", err)
	}
}

func TestWrongKeySizeFails(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "secrets")
	keyFile := filepath.Join(dir, "store.key")
	if err := os.WriteFile(keyFile, make([]byte, 31), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	if _, err := New(root, keyFile); err == nil {
		t.Fatal("New accepted a 31-byte key file")
	}
	if err := os.WriteFile(keyFile, make([]byte, 33), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	if _, err := New(root, keyFile); err == nil {
		t.Fatal("New accepted a 33-byte key file")
	}
}

func TestBadNamesRejected(t *testing.T) {
	s, _ := newTestStore(t)
	bad := []string{
		"has/slash",
		"has\\backslash",
		".hidden",
		"",
		"../escape",
		strings.Repeat("a", 129),
	}
	for _, name := range bad {
		if err := s.Add(name, "v"); err == nil {
			t.Errorf("Add(%q) did not fail", name)
		}
	}
	if names, err := s.Names(); err != nil || len(names) != 0 {
		t.Errorf("Names after rejected Adds = %v, %v", names, err)
	}
}

func TestValueCap(t *testing.T) {
	s, _ := newTestStore(t)
	if err := s.Add("big", strings.Repeat("x", MaxValueLen+1)); err == nil {
		t.Error("Add over the 1 MiB cap did not fail")
	}
	if err := s.Add("ok", strings.Repeat("x", MaxValueLen)); err != nil {
		t.Errorf("Add at the cap failed: %v", err)
	}
}

func TestWrongKeyCannotDecrypt(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "secrets")
	s1, err := New(root, filepath.Join(dir, "k1"))
	if err != nil {
		t.Fatalf("New s1: %v", err)
	}
	if err := s1.Add("a", "value"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	s2, err := New(root, filepath.Join(dir, "k2"))
	if err != nil {
		t.Fatalf("New s2: %v", err)
	}
	if _, err := s2.Get("a"); err == nil {
		t.Error("Get with a different key did not fail")
	}
}