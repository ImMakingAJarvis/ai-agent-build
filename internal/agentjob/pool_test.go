package agentjob

import "testing"

// PoolFor maps drivers and tags onto pools (Design §3's table, card pgq-9).
func TestPoolFor(t *testing.T) {
	tests := []struct {
		name string
		sp   Spec
		want string
	}{
		{"empty driver is brain", Spec{}, PoolBrain},
		{"local driver is brain", Spec{Driver: "local"}, PoolBrain},
		{"superagent is brain", Spec{Driver: "superagent"}, PoolBrain},
		{"igpu driver is igpu", Spec{Driver: "igpu"}, PoolIGPU},
		{"sonnet is cloud", Spec{Driver: "sonnet"}, PoolCloud},
		{"opus is cloud", Spec{Driver: "opus"}, PoolCloud},
		{"fable is cloud", Spec{Driver: "fable"}, PoolCloud},
		{"loop is loop", Spec{Driver: "loop"}, PoolLoop},
		{"unknown driver is its own pool", Spec{Driver: "exotic"}, "exotic"},
		{"photo tag beats the driver", Spec{Driver: "sonnet", Tags: []string{TagPhoto}}, PoolPhoto},
		{"photo tag on local", Spec{Tags: []string{"photo"}}, PoolPhoto},
	}
	for _, tc := range tests {
		if got := PoolFor(tc.sp); got != tc.want {
			t.Errorf("%s: PoolFor = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestAffinityFor(t *testing.T) {
	tests := []struct {
		name string
		sp   Spec
		def  string
		want string
	}{
		{"no tags takes the default", Spec{}, "box", "box"},
		{"node tag pins", Spec{Tags: []string{"node:m1"}}, "box", "m1"},
		{"anywhere frees", Spec{Tags: []string{"anywhere"}}, "box", AffinityAny},
		{"node tag beats the default", Spec{Tags: []string{"x", "node:m2"}}, "box", "m2"},
		{"empty def falls back to box", Spec{}, "", DefaultAffinity},
		{"bare node: tag is not a pin", Spec{Tags: []string{"node:"}}, "box", "box"},
		{"configured default applies", Spec{}, "m3", "m3"},
	}
	for _, tc := range tests {
		if got := AffinityFor(tc.sp, tc.def); got != tc.want {
			t.Errorf("%s: AffinityFor = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestDefaultAffinitySetting(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	if got := s.DefaultAffinity(); got != DefaultAffinity {
		t.Errorf("unset: DefaultAffinity = %q, want %q", got, DefaultAffinity)
	}
	if err := s.SetSetting("default_affinity", "m9"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if got := s.DefaultAffinity(); got != "m9" {
		t.Errorf("set: DefaultAffinity = %q, want m9", got)
	}
}
