// Package facts reads config/facts.yaml: the named values several services
// rely on, the retired values that must not reappear, and the allowlist of
// files that may spell a value literally. Spec: specs/facts.md.
package facts

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ImMakingAJarvis/ai-agent-build/config"
)

// EnvFile names the env var that overrides the embedded facts file.
const EnvFile = "FACTS_FILE"

// Fact is one named value. Value is a scalar or a list of scalars.
type Fact struct {
	Value yaml.Node `yaml:"value"`
	Why   string    `yaml:"why"`
	// Literal opts a fact out of the drift test's literal check
	// (specs/facts_drift_test.go). Nil means true: the fact's value is
	// grep-worthy. Set `literal: false` for a value that is a common word
	// (a person's name), where matching it in prose, action ids and email
	// domains is noise rather than drift.
	Literal *bool `yaml:"literal,omitempty"`
}

// ChecksLiteral reports whether the drift test greps for this fact's value.
func (f Fact) ChecksLiteral() bool { return f.Literal == nil || *f.Literal }

// Retired is an old value that must not appear in active files.
type Retired struct {
	Value string `yaml:"value"`
	Was   string `yaml:"was"`
	Since string `yaml:"since"`
}

// File is a parsed facts file.
type File struct {
	Facts   map[string]Fact `yaml:"facts"`
	Retire  []Retired       `yaml:"retired"`
	AllowGl []string        `yaml:"allow"`

	allow []*regexp.Regexp
}

// Parse reads facts YAML from data.
func Parse(data []byte) (*File, error) {
	var f File
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("facts: %w", err)
	}
	for k, fact := range f.Facts {
		switch fact.Value.Kind {
		case yaml.ScalarNode:
		case yaml.SequenceNode:
			for _, c := range fact.Value.Content {
				if c.Kind != yaml.ScalarNode {
					return nil, fmt.Errorf("facts: %s: list items must be scalars", k)
				}
			}
		default:
			return nil, fmt.Errorf("facts: %s: value must be a scalar or a list", k)
		}
	}
	for _, g := range f.AllowGl {
		re, err := globRegexp(g)
		if err != nil {
			return nil, fmt.Errorf("facts: allow %q: %w", g, err)
		}
		f.allow = append(f.allow, re)
	}
	return &f, nil
}

// Load reads and parses the facts file at path.
func Load(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Default returns the facts for this process: the file named by FACTS_FILE
// when set and readable, else the copy embedded in the binary.
func Default() *File {
	if p := os.Getenv(EnvFile); p != "" {
		if f, err := Load(p); err == nil {
			return f
		} else {
			fmt.Fprintf(os.Stderr, "facts: %s=%s: %v; using the embedded copy\n", EnvFile, p, err)
		}
	}
	f, err := Parse(config.FactsYAML)
	if err != nil {
		panic(err) // the embedded file is checked by this package's tests
	}
	return f
}

// Get returns the value of a scalar fact. ok is false for an unknown key
// or a list fact (use List).
func (f *File) Get(key string) (string, bool) {
	fact, ok := f.Facts[key]
	if !ok || fact.Value.Kind != yaml.ScalarNode {
		return "", false
	}
	return fact.Value.Value, true
}

// Int returns a scalar fact as an integer.
func (f *File) Int(key string) (int, bool) {
	s, ok := f.Get(key)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// List returns the values of a fact; a scalar is a one-item list. Nil for
// an unknown key.
func (f *File) List(key string) []string {
	fact, ok := f.Facts[key]
	if !ok {
		return nil
	}
	if fact.Value.Kind == yaml.ScalarNode {
		return []string{fact.Value.Value}
	}
	out := make([]string, 0, len(fact.Value.Content))
	for _, c := range fact.Value.Content {
		out = append(out, c.Value)
	}
	return out
}

// Retired returns the retired values.
func (f *File) Retired() []Retired { return f.Retire }

// Allowed reports whether the repo-relative path matches an allow glob.
func (f *File) Allowed(path string) bool {
	path = strings.TrimPrefix(strings.ReplaceAll(path, "\\", "/"), "./")
	for _, re := range f.allow {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

// globRegexp compiles a glob: * and ? stay inside a path segment, ** crosses
// slashes, and a trailing /** also matches the directory's contents only.
func globRegexp(g string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(g); i++ {
		switch c := g[i]; c {
		case '*':
			if i+1 < len(g) && g[i+1] == '*' {
				b.WriteString(".*")
				i++
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}
