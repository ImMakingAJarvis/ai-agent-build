package registry

import (
	"testing"
)

// lookupFile is a small in-memory registry for the lookup tests: three
// enabled and two disabled entries with distinct capability sets, in this
// file order. Built directly so the tests exercise the lookup logic, not
// Parse.
func lookupFile() *File {
	return &File{
		Models: []Model{
			{
				ID:           "on-chat",
				DisplayName:  "On Chat",
				Enabled:      true,
				Roles:        []string{"executor"},
				Capabilities: []string{"chat", "image.generate"},
			},
			{
				ID:           "on-vlm",
				DisplayName:  "On VLM",
				Enabled:      true,
				Roles:        []string{"executor"},
				Capabilities: []string{"image.describe", "image.generate"},
			},
			{
				ID:           "off-gen",
				DisplayName:  "Off Gen",
				Enabled:      false,
				Roles:        []string{"executor"},
				Capabilities: []string{"image.generate"},
			},
			{
				ID:           "on-plain",
				DisplayName:  "On Plain",
				Enabled:      true,
				Roles:        []string{"planner"},
			},
			{
				ID:           "off-plain",
				DisplayName:  "Off Plain",
				Enabled:      false,
				Roles:        []string{"planner"},
			},
		},
	}
}

func TestGet(t *testing.T) {
	f := lookupFile()

	t.Run("found enabled", func(t *testing.T) {
		m, ok := f.Get("on-chat")
		if !ok {
			t.Fatal("Get(on-chat) = false, want true")
		}
		if m.ID != "on-chat" || !m.Enabled {
			t.Errorf("Get(on-chat) = %+v, want the enabled on-chat entry", m)
		}
	})

	t.Run("found disabled", func(t *testing.T) {
		// Get is not gated on Enabled: a disabled entry is still found.
		m, ok := f.Get("off-gen")
		if !ok {
			t.Fatal("Get(off-gen) = false, want true (disabled entries are found)")
		}
		if m.ID != "off-gen" || m.Enabled {
			t.Errorf("Get(off-gen) = %+v, want the disabled off-gen entry", m)
		}
	})

	t.Run("missing", func(t *testing.T) {
		if _, ok := f.Get("no-such"); ok {
			t.Fatal("Get(no-such) = true, want false")
		}
	})
}

func TestServes(t *testing.T) {
	f := lookupFile()
	byID := make(map[string]Model, len(f.Models))
	for _, m := range f.Models {
		byID[m.ID] = m
	}
	cases := []struct {
		id   string
		cap  string
		want bool
	}{
		{"on-chat", "chat", true},
		{"on-chat", "image.generate", true},
		{"on-chat", "image.describe", false},
		{"on-vlm", "image.describe", true},
		{"on-plain", "chat", false}, // no capabilities at all
		{"off-plain", "chat", false},
	}
	for _, tc := range cases {
		t.Run(tc.id+"/"+tc.cap, func(t *testing.T) {
			if got := byID[tc.id].Serves(tc.cap); got != tc.want {
				t.Errorf("%s.Serves(%q) = %v, want %v", tc.id, tc.cap, got, tc.want)
			}
		})
	}
}

func TestByCapabilityEnabledOnly(t *testing.T) {
	f := lookupFile()
	got := f.ByCapability("image.generate")
	// on-chat and on-vlm serve image.generate and are enabled; off-gen
	// serves it too but is disabled, so it must not appear. File order.
	want := []string{"on-chat", "on-vlm"}
	if !sameStrings(idsOf(got), want) {
		t.Fatalf("ByCapability(image.generate) = %v, want %v (enabled only, file order)", idsOf(got), want)
	}
}

func TestByCapabilityUnknownIsEmpty(t *testing.T) {
	f := lookupFile()
	got := f.ByCapability("no.such.capability")
	if got == nil {
		t.Fatal("ByCapability(unknown) = nil, want a non-nil empty slice")
	}
	if len(got) != 0 {
		t.Fatalf("ByCapability(unknown) = %v, want empty", idsOf(got))
	}
}
