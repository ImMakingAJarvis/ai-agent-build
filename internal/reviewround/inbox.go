package reviewround

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const maxTreeBytes int64 = 64 << 20

// Bundle is the complete input for one reviewer inbox round. Tree is the
// GitHub tarball at the head SHA. SincePatch is nil in round 1. Earlier holds
// the verdict.json and response.json of each earlier round.
type Bundle struct {
	Tree        []byte
	ChangePatch []byte
	SincePatch  []byte
	Request     Request
	Earlier     []Earlier
}

// Earlier is the saved verdict and, when present, response for one earlier
// review round.
type Earlier struct {
	Round    int
	Verdict  []byte
	Response []byte
}

// ExtractTree extracts a GitHub source tarball below dest, removing the
// owner-repository-SHA wrapper from each entry name.
func ExtractTree(tarGz []byte, dest string) error {
	gz, err := gzip.NewReader(bytes.NewReader(tarGz))
	if err != nil {
		return err
	}
	defer gz.Close()

	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}

	tr := tar.NewReader(gz)
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		name := stripTreePrefix(hdr.Name)
		if unsafeTreePath(name) {
			return fmt.Errorf("reviewround: bad entry path %q", name)
		}
		if unsafeTreePath(hdr.Name) {
			return fmt.Errorf("reviewround: bad entry path %q", hdr.Name)
		}
		if name == "" || name == "." || hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			return fmt.Errorf("reviewround: bad entry path %q", name)
		}
		if hdr.Size < 0 {
			return fmt.Errorf("reviewround: invalid entry size %d", hdr.Size)
		}
		if hdr.Size > maxTreeBytes-total {
			return fmt.Errorf("reviewround: tree too large")
		}

		data, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		if int64(len(data)) != hdr.Size {
			return fmt.Errorf("reviewround: truncated entry %q", name)
		}
		if int64(len(data)) > maxTreeBytes-total {
			return fmt.Errorf("reviewround: tree too large")
		}
		total += int64(len(data))

		target := filepath.Join(dest, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			return err
		}
	}
}

// stripTreePrefix removes the first slash-delimited path component. GitHub
// tarballs put every entry below owner-repository-SHA.
func stripTreePrefix(name string) string {
	if i := strings.IndexByte(name, '/'); i >= 0 {
		return name[i+1:]
	}
	return ""
}

// unsafeTreePath reports absolute paths, parent elements, and .git elements.
// Tar entry names always use slash separators, including on non-Unix hosts.
func unsafeTreePath(name string) bool {
	if filepath.IsAbs(name) || strings.HasPrefix(name, "/") {
		return true
	}
	for _, element := range strings.Split(name, "/") {
		if element == ".." || element == ".git" {
			return true
		}
	}
	return false
}

// WriteInbox writes one self-contained reviewer inbox directory.
func WriteInbox(ioDir string, pr, round int, b Bundle) error {
	dir := filepath.Join(ioDir, fmt.Sprintf("pr-%d-r%d", pr, round))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := ExtractTree(b.Tree, filepath.Join(dir, "tree")); err != nil {
		return err
	}
	if err := writeFile(dir, "change.patch", b.ChangePatch); err != nil {
		return err
	}
	if b.SincePatch != nil {
		if err := writeFile(dir, "since.patch", b.SincePatch); err != nil {
			return err
		}
	}
	if err := writeJSON(dir, "request.json", b.Request); err != nil {
		return err
	}
	for _, earlier := range b.Earlier {
		roundDir := filepath.Join(dir, fmt.Sprintf("round-%d", earlier.Round))
		if err := writeFile(roundDir, "verdict.json", earlier.Verdict); err != nil {
			return err
		}
		if len(earlier.Response) > 0 {
			if err := writeFile(roundDir, "response.json", earlier.Response); err != nil {
				return err
			}
		}
	}
	return nil
}
