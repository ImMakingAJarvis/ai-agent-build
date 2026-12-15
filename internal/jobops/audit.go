package jobops

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

// FileAudit returns a function that appends audit entries to a JSONL file.
// The file is opened with O_APPEND and created with mode 0600 if it does not
// exist. Each call to the returned function writes one JSON line.
func FileAudit(path string) func(Entry) {
	return func(e Entry) {
		data, err := json.Marshal(e)
		if err != nil {
			// Audit failures are silent — better to lose the entry than to
			// crash the operation being audited.
			return
		}
		data = append(data, '\n')

		// Ensure the directory exists.
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return
		}

		// Open the file with O_APPEND so concurrent writers do not overwrite.
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return
		}
		defer f.Close()

		_, _ = f.Write(data)
	}
}

// ReadAudit returns the last n entries from the audit log, newest first.
// If n is <= 0 or larger than the file, it returns all entries (oldest first).
// If n is positive and less than the file size, it returns the last n entries
// in reverse chronological order (newest first).
func ReadAudit(path string, n int) ([]Entry, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	var entries []Entry
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil {
			// Skip malformed lines.
			continue
		}
		entries = append(entries, e)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading audit log: %w", err)
	}

	// If n is positive and less than the number of entries, take the last n.
	if n > 0 && n < len(entries) {
		entries = entries[len(entries)-n:]
		// Reverse to newest first.
		for i, j := 0, len(entries)-1; i < j; i, j = i+1, j-1 {
			entries[i], entries[j] = entries[j], entries[i]
		}
	}

	return entries, nil
}

// DefaultAuditPath returns the default path for the job operations audit log:
// <dataDir>/jobops-audit.jsonl.
func DefaultAuditPath() string {
	return filepath.Join(agentjob.DataDir(), "jobops-audit.jsonl")
}

// AuditPath returns the path of the job operations audit log: $JOBOPS_AUDIT
// when set, otherwise DefaultAuditPath.
func AuditPath() string {
	if p := os.Getenv("JOBOPS_AUDIT"); p != "" {
		return p
	}
	return DefaultAuditPath()
}

// AuditEntry is a convenience constructor for an audit entry with the current
// time and a caller identity. It is meant for the MCP server and CLI to call
// after an operation completes.
func AuditEntry(caller string, role Role, op string, job string, args map[string]any, ok bool, err error) Entry {
	e := Entry{
		At:     time.Now(),
		Caller: caller,
		Role:   role,
		Op:     op,
		Job:    job,
		Args:   args,
		OK:     ok,
	}
	if err != nil {
		e.Error = err.Error()
	}
	return e
}