package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestDefaultValid(t *testing.T) {
	c := Default()
	if err := c.Validate(); err != nil {
		t.Fatalf("Default() does not validate: %v", err)
	}
	if got, want := c.Engine.URL, "http://127.0.0.1:11434"; got != want {
		t.Errorf("Engine.URL = %q, want %q", got, want)
	}
	if got, want := c.Engine.SlotDir, "/var/lib/jarvis/slots"; got != want {
		t.Errorf("Engine.SlotDir = %q, want %q", got, want)
	}
	if !reflect.DeepEqual(c.Slots, []int{0}) {
		t.Errorf("Slots = %v, want [0]", c.Slots)
	}
	if got, want := c.SnapshotMinTokens, 900; got != want { // docs/runtime/measurements.md
		t.Errorf("SnapshotMinTokens = %d, want %d", got, want)
	}
	if got, want := c.InlineWaitMS, 300; got != want {
		t.Errorf("InlineWaitMS = %d, want %d", got, want)
	}
	if got, want := c.SpillBytes, 8192; got != want {
		t.Errorf("SpillBytes = %d, want %d", got, want)
	}
	if got, want := c.MaxTicks, 200; got != want {
		t.Errorf("MaxTicks = %d, want %d", got, want)
	}
	if got, want := c.MaxTaskTokens, 100000; got != want {
		t.Errorf("MaxTaskTokens = %d, want %d", got, want)
	}
	if got, want := c.AfterEditTimeoutSeconds, 300; got != want {
		t.Errorf("AfterEditTimeoutSeconds = %d, want %d", got, want)
	}
	if got, want := c.MaxStopBlocks, 5; got != want { // card ELR-132
		t.Errorf("MaxStopBlocks = %d, want %d", got, want)
	}
	got := [4]int{c.Timeouts.QuickSeconds, c.Timeouts.NormalSeconds, c.Timeouts.MaxOpHours, c.Timeouts.StallMinutes}
	if want := [4]int{30, 600, 24, 10}; got != want {
		t.Errorf("Timeouts = %v, want %v", got, want)
	}
}

// TestEngineModelDefault (card m6-2k): the model the runtime drives
// defaults to "brain", and the file's engine.model overrides it without
// touching the other engine keys.
func TestEngineModelDefault(t *testing.T) {
	if got, want := Default().Engine.Model, "brain"; got != want {
		t.Errorf("Engine.Model = %q, want %q", got, want)
	}
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("engine:\n  model: igpu\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Engine.Model, "igpu"; got != want {
		t.Errorf("Engine.Model = %q, want %q (the file's engine.model)", got, want)
	}
	if got, want := c.Engine.URL, Default().Engine.URL; got != want {
		t.Errorf("Engine.URL = %q, want the default %q", got, want)
	}
}

// TestEngineMLock (card m7-3f): Engine.MLock defaults to false and an
// overlay with engine: {mlock: true} loads true.
func TestEngineMLock(t *testing.T) {
	if Default().Engine.MLock {
		t.Error("Engine.MLock = true, want false by default")
	}
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("engine:\n  mlock: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if !c.Engine.MLock {
		t.Error("Engine.MLock = false, want true (the file's engine.mlock)")
	}
	if got, want := c.Engine.URL, Default().Engine.URL; got != want {
		t.Errorf("Engine.URL = %q, want the default %q", got, want)
	}
}

func TestLoadMissingFileIsDefault(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err != nil {
		t.Fatalf("Load(missing file) = %v, want no error", err)
	}
	if !reflect.DeepEqual(c, Default()) {
		t.Errorf("Load(missing file) =\n%+v\nwant Default()\n%+v", c, Default())
	}
}

func TestLoadOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("slots: [0, 1]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	want := Default()
	want.Slots = []int{0, 1}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("Load(overlay) =\n%+v\nwant (only Slots changed)\n%+v", c, want)
	}
}

func TestLoadUnknownKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("slots: [0]\nbogus_key: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load(file with unknown key) = nil error, want an error")
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"no slots", func(c *Config) { c.Slots = nil }},
		{"empty slots", func(c *Config) { c.Slots = []int{} }},
		{"negative slot", func(c *Config) { c.Slots = []int{-1} }},
		{"empty engine url", func(c *Config) { c.Engine.URL = "" }},
		{"negative snapshot_min_tokens", func(c *Config) { c.SnapshotMinTokens = -1 }},
		{"negative inline_wait_ms", func(c *Config) { c.InlineWaitMS = -1 }},
		{"negative spill_bytes", func(c *Config) { c.SpillBytes = -1 }},
		{"negative max_ticks", func(c *Config) { c.MaxTicks = -1 }},
		{"negative max_task_tokens", func(c *Config) { c.MaxTaskTokens = -1 }},
		{"negative after_edit_timeout_seconds", func(c *Config) { c.AfterEditTimeoutSeconds = -1 }},
		{"zero max_stop_blocks", func(c *Config) { c.MaxStopBlocks = 0 }},
		{"negative quick_seconds", func(c *Config) { c.Timeouts.QuickSeconds = -1 }},
		{"negative normal_seconds", func(c *Config) { c.Timeouts.NormalSeconds = -1 }},
		{"negative max_op_hours", func(c *Config) { c.Timeouts.MaxOpHours = -1 }},
		{"negative stall_minutes", func(c *Config) { c.Timeouts.StallMinutes = -1 }},
		{"negative loopd.shutdown_grace_seconds", func(c *Config) { c.Loopd.ShutdownGraceSeconds = -1 }},
		{"empty loopd.listen", func(c *Config) { c.Loopd.Listen = "" }},
		{"non-loopback ui_listen without TLS", func(c *Config) { c.Loopd.UIListen = ":9111" }},
		{"non-loopback ui_listen with only cert", func(c *Config) {
			c.Loopd.UIListen = "0.0.0.0:9111"
			c.Loopd.UITLSCert = "/etc/loopd/ui.pem"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Errorf("Validate() = nil, want an error for %s", tc.name)
			}
		})
	}
}

func TestLoopdDefaults(t *testing.T) {
	c := Default()
	if got, want := c.Loopd.TokenFile, "/run/loopd/token"; got != want {
		t.Errorf("Loopd.TokenFile = %q, want %q", got, want)
	}
	if got, want := c.Loopd.ShutdownGraceSeconds, 60; got != want {
		t.Errorf("Loopd.ShutdownGraceSeconds = %d, want %d", got, want)
	}
	if got, want := c.Loopd.Listen, "127.0.0.1:9110"; got != want {
		t.Errorf("Loopd.Listen = %q, want %q", got, want)
	}
	if c.Loopd.TLSCert != "" || c.Loopd.TLSKey != "" {
		t.Errorf("Loopd TLS defaults = %q/%q, want both empty", c.Loopd.TLSCert, c.Loopd.TLSKey)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with loopd keys does not validate: %v", err)
	}
}

func TestLoopdNegativeGraceRejected(t *testing.T) {
	c := Default()
	c.Loopd.ShutdownGraceSeconds = -1
	if err := c.Validate(); err == nil {
		t.Fatal("Validate() = nil, want an error for negative loopd.shutdown_grace_seconds")
	}
}

func TestLoopdUnknownKeyRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("loopd:\n  bogus_key: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("Load(file with unknown loopd key) = nil error, want an error")
	}
}

// TestLoopdTLSRoundTrip (card m9-6n): loopd.tls_cert and loopd.tls_key
// round-trip through the YAML — a snippet Load reads them, and a full
// Config.YAML write comes back unchanged.
func TestLoopdTLSRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("loopd:\n  tls_cert: /etc/loopd/cert.pem\n  tls_key: /etc/loopd/key.pem\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if c.Loopd.TLSCert != "/etc/loopd/cert.pem" || c.Loopd.TLSKey != "/etc/loopd/key.pem" {
		t.Errorf("Load = %q/%q, want /etc/loopd/cert.pem//etc/loopd/key.pem", c.Loopd.TLSCert, c.Loopd.TLSKey)
	}
	if c.Loopd.Listen != Default().Loopd.Listen {
		t.Errorf("Loopd.Listen = %q, want the default %q", c.Loopd.Listen, Default().Loopd.Listen)
	}

	c.Loopd.TLSCert = "/var/lib/loopd/tls/full.pem"
	c.Loopd.TLSKey = "/var/lib/loopd/tls/full.key"
	again := filepath.Join(t.TempDir(), "loopd2.yaml")
	if err := os.WriteFile(again, []byte(c.YAML()), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Load(again)
	if err != nil {
		t.Fatalf("Load(YAML()) = %v", err)
	}
	// Compare the loopd section: the whole-config round trip is not
	// byte-exact (Default's nil slices marshal as [] and come back
	// empty), which this card does not change.
	if !reflect.DeepEqual(got.Loopd, c.Loopd) {
		t.Errorf("loopd section after round trip = %+v, want %+v", got.Loopd, c.Loopd)
	}
}

// TestLoopdUIListenTLS (card m9-6n, LAN deployment): the UI-only TLS
// listener's keys round-trip through YAML, Validate accepts a loopback
// ui_listen without a pair, and the default keeps the listener off.
func TestLoopdUIListenTLS(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	yaml := "loopd:\n  ui_listen: \":9111\"\n" +
		"  ui_tls_cert: /etc/loopd/ui.pem\n  ui_tls_key: /etc/loopd/ui.key\n"
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if c.Loopd.UIListen != ":9111" || c.Loopd.UITLSCert != "/etc/loopd/ui.pem" || c.Loopd.UITLSKey != "/etc/loopd/ui.key" {
		t.Errorf("Load = %q/%q/%q, want :9111//etc/loopd/ui.pem//etc/loopd/ui.key",
			c.Loopd.UIListen, c.Loopd.UITLSCert, c.Loopd.UITLSKey)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() with a ui_listen pair = %v, want nil", err)
	}
	// A loopback ui_listen needs no pair.
	c.Loopd.UIListen = "127.0.0.1:9111"
	c.Loopd.UITLSCert, c.Loopd.UITLSKey = "", ""
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() loopback ui_listen without a pair = %v, want nil", err)
	}
	if Default().Loopd.UIListen != "" {
		t.Errorf("Default().Loopd.UIListen = %q, want empty", Default().Loopd.UIListen)
	}
}

func TestPermissionsLoadFromYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	yaml := "permissions:\n" +
		"  allow:\n" +
		"    - tool: read_file\n" +
		"      pattern: \"docs/*.md\"\n" +
		"  deny:\n" +
		"    - tool: shell\n" +
		"      pattern: \"rm*\"\n"
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if want := []PermRule{{Tool: "read_file", Pattern: "docs/*.md"}}; !reflect.DeepEqual(c.Permissions.Allow, want) {
		t.Errorf("Permissions.Allow = %v, want %v", c.Permissions.Allow, want)
	}
	if want := []PermRule{{Tool: "shell", Pattern: "rm*"}}; !reflect.DeepEqual(c.Permissions.Deny, want) {
		t.Errorf("Permissions.Deny = %v, want %v", c.Permissions.Deny, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a loaded permission config", err)
	}
}

func TestPermissionsDefaultEmpty(t *testing.T) {
	c := Default()
	if len(c.Permissions.Allow) != 0 {
		t.Errorf("Default().Permissions.Allow = %v, want empty", c.Permissions.Allow)
	}
	if len(c.Permissions.Deny) != 0 {
		t.Errorf("Default().Permissions.Deny = %v, want empty", c.Permissions.Deny)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default().Validate() = %v, want nil (empty permissions are valid)", err)
	}
}

func TestPermissionsEmptyToolRejected(t *testing.T) {
	c := Default()
	c.Permissions.Allow = []PermRule{{Tool: "", Pattern: "*.md"}}
	if err := c.Validate(); err == nil {
		t.Error("Validate() = nil, want an error for an empty allow tool")
	}
	// The deny list is checked the same way.
	c2 := Default()
	c2.Permissions.Deny = []PermRule{{Tool: "", Pattern: "rm*"}}
	if err := c2.Validate(); err == nil {
		t.Error("Validate() = nil, want an error for an empty deny tool")
	}
}

func TestPermissionsBadPatternRejected(t *testing.T) {
	c := Default()
	c.Permissions.Allow = []PermRule{{Tool: "read_file", Pattern: "[unclosed"}}
	if err := c.Validate(); err == nil {
		t.Fatal("Validate() = nil, want an error for a malformed permission pattern")
	}
	// A valid pattern on the same list still passes, so the rejection is
	// about the pattern, not the tool.
	c.Permissions.Allow = []PermRule{{Tool: "read_file", Pattern: "*.md"}}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a well-formed pattern", err)
	}
}

func TestWorkspaceDefaults(t *testing.T) {
	c := Default()
	if got, want := c.Workspace.Root, "/var/lib/jarvis/workspaces"; got != want {
		t.Errorf("Workspace.Root = %q, want %q", got, want)
	}
	if got, want := c.Workspace.Repo, "/home/agent/ai-agent-build"; got != want {
		t.Errorf("Workspace.Repo = %q, want %q", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with workspace keys does not validate: %v", err)
	}
}

func TestWorkspaceEmptyRepoRejected(t *testing.T) {
	c := Default()
	c.Workspace.Repo = ""
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "workspace.repo") {
		t.Fatalf("Validate() with empty workspace.repo = %v, want an error naming workspace.repo", err)
	}
	// The root is checked the same way.
	c2 := Default()
	c2.Workspace.Root = ""
	if err := c2.Validate(); err == nil {
		t.Error("Validate() = nil, want an error for an empty workspace.root")
	}
}

func TestApprovalDefaultsInConfig(t *testing.T) {
	c := Default()
	if c.ApprovalExpiryHours != 24 {
		t.Errorf("Default() approval_expiry_hours = %d, want 24", c.ApprovalExpiryHours)
	}
	if c.ApprovalRemindMinutes != 60 {
		t.Errorf("Default() approval_remind_minutes = %d, want 60", c.ApprovalRemindMinutes)
	}
	if c.OwnerDiscordID != "" {
		t.Errorf("Default() owner_discord_id = %q, want empty", c.OwnerDiscordID)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with approval keys does not validate: %v", err)
	}
}

func TestNegativeApprovalExpiryRejected(t *testing.T) {
	c := Default()
	c.ApprovalExpiryHours = -1
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "approval_expiry_hours") {
		t.Fatalf("Validate() with negative approval_expiry_hours = %v, want an error naming it", err)
	}
	c2 := Default()
	c2.ApprovalRemindMinutes = -1
	if err := c2.Validate(); err == nil || !strings.Contains(err.Error(), "approval_remind_minutes") {
		t.Fatalf("Validate() with negative approval_remind_minutes = %v, want an error naming it", err)
	}
}

// TestApproverDisabledByDefault (card ELR-115): the Discord approver is
// off unless the config turns it on — approvals stay on the API until
// the owner opts in.
func TestApproverDisabledByDefault(t *testing.T) {
	if Default().Discord.Approver {
		t.Error("Default() discord.approver = true, want false")
	}
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("slots:\n  - 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if c.Discord.Approver {
		t.Error("config without a discord section: approver = true, want false")
	}
	path2 := filepath.Join(t.TempDir(), "loopd2.yaml")
	if err := os.WriteFile(path2, []byte("discord:\n  approver: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2, err := Load(path2)
	if err != nil {
		t.Fatalf("Load(discord.approver: true) = %v", err)
	}
	if !c2.Discord.Approver {
		t.Error("discord.approver: true did not turn the approver on")
	}
}

func TestInstructionFilesDefaultEmpty(t *testing.T) {
	if got := Default().InstructionFiles; len(got) != 0 {
		t.Errorf("Default().InstructionFiles = %v, want empty", got)
	}
}

func TestInstructionFilesEmptyEntryRejected(t *testing.T) {
	c := Default()
	c.InstructionFiles = []string{"/briefs/driver.md", ""}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "instruction_files") {
		t.Fatalf("Validate() with an empty instruction_files entry = %v, want an error naming instruction_files", err)
	}
	// A well-formed list still validates.
	c2 := Default()
	c2.InstructionFiles = []string{"/briefs/driver.md"}
	if err := c2.Validate(); err != nil {
		t.Errorf("Validate() with a non-empty entry = %v, want nil", err)
	}
}

func TestSchedDefaults(t *testing.T) {
	c := Default()
	want := map[string]int{"voice": 100, "chat": 90, "fix": 70, "build": 50, "background": 20}
	if !reflect.DeepEqual(c.Sched.Priorities, want) {
		t.Errorf("Sched.Priorities = %v, want %v", c.Sched.Priorities, want)
	}
	if got, want := c.Sched.AgingPerMinute, 0.5; got != want {
		t.Errorf("Sched.AgingPerMinute = %v, want %v", got, want)
	}
	if got, want := c.Sched.ReservationFloor, 90; got != want {
		t.Errorf("Sched.ReservationFloor = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with sched keys does not validate: %v", err)
	}
}

// TestSchedOverlayKeepsOtherClasses (card M5.1a): a file that sets only
// {voice: 95} must keep the other four classes. The decoder merges a
// partial mapping into the existing map (Load also re-merges any default
// class the file did not set, which is what an explicit null would
// otherwise wipe), so only the named class changes.
func TestSchedOverlayKeepsOtherClasses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("sched:\n  priorities:\n    voice: 95\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Sched.Priorities["voice"], 95; got != want {
		t.Errorf("voice = %d, want %d", got, want)
	}
	for class, want := range map[string]int{"chat": 90, "fix": 70, "build": 50, "background": 20} {
		if got := c.Sched.Priorities[class]; got != want {
			t.Errorf("%s = %d, want %d (a file that sets one class keeps the others)", class, got, want)
		}
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a partial priorities overlay", err)
	}
}

func TestSchedValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"negative priority", func(c *Config) { c.Sched.Priorities["fix"] = -1 }},
		{"negative aging", func(c *Config) { c.Sched.AgingPerMinute = -0.5 }},
		{"floor 0", func(c *Config) { c.Sched.ReservationFloor = 0 }},
		{"missing background", func(c *Config) { delete(c.Sched.Priorities, "background") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Errorf("Validate() = nil, want an error for %s", tc.name)
			}
		})
	}
}

func TestReservationsDefaults(t *testing.T) {
	c := Default()
	if got, want := c.Sched.Slots, 2; got != want {
		t.Errorf("Sched.Slots = %d, want %d", got, want)
	}
	if !reflect.DeepEqual(c.Sched.Reservations, []Reservation{{Slots: 1, MinPriority: 90}}) {
		t.Errorf("Sched.Reservations = %v, want [{1 90}]", c.Sched.Reservations)
	}
	if got, want := c.Sched.Floor(), 90; got != want {
		t.Errorf("Floor() = %d, want %d", got, want)
	}
}

func TestFloorFallback(t *testing.T) {
	c := Default()
	c.Sched.Reservations = nil
	if got, want := c.Sched.Floor(), 90; got != want {
		t.Errorf("Floor() with an empty list = %d, want ReservationFloor %d", got, c.Sched.ReservationFloor)
	}
	c.Sched.ReservationFloor = 80
	if got, want := c.Sched.Floor(), 80; got != want {
		t.Errorf("Floor() with an empty list = %d, want ReservationFloor %d", got, c.Sched.ReservationFloor)
	}
}

func TestFloorIsSmallestThreshold(t *testing.T) {
	c := Default()
	c.Sched.Reservations = []Reservation{{Slots: 1, MinPriority: 100}, {Slots: 1, MinPriority: 90}}
	if got, want := c.Sched.Floor(), 90; got != want {
		t.Errorf("Floor() = %d, want 90 (the smallest MinPriority)", got)
	}
}

func TestReservationsValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"sched.slots 0", func(c *Config) { c.Sched.Slots = 0 }},
		{"reservation slots 0", func(c *Config) { c.Sched.Reservations[0].Slots = 0 }},
		{"reservation min_priority 0", func(c *Config) { c.Sched.Reservations[0].MinPriority = 0 }},
		{"reserved total equals slots", func(c *Config) {
			c.Sched.Reservations = []Reservation{{Slots: 1, MinPriority: 90}, {Slots: 1, MinPriority: 80}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Errorf("Validate() = nil, want an error for %s", tc.name)
			}
		})
	}
}

// TestReservationsOverlayReplacesList (card M5.2a): a file that sets
// 'reservations:' replaces the whole list — a list is not merged — and
// 'reservations: []' means no reservations, so Floor falls back to
// reservation_floor.
func TestReservationsOverlayReplacesList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("sched:\n  slots: 4\n  reservations:\n    - slots: 1\n      min_priority: 80\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Sched.Slots, 4; got != want {
		t.Errorf("Sched.Slots = %d, want %d", got, want)
	}
	if !reflect.DeepEqual(c.Sched.Reservations, []Reservation{{Slots: 1, MinPriority: 80}}) {
		t.Errorf("Sched.Reservations = %v, want [{1 80}] (the file's list replaces the default, not merges into it)", c.Sched.Reservations)
	}
	if got, want := c.Sched.Floor(), 80; got != want {
		t.Errorf("Floor() = %d, want 80", got)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a custom reservations list", err)
	}

	path2 := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path2, []byte("sched:\n  reservations: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2, err := Load(path2)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if len(c2.Sched.Reservations) != 0 {
		t.Errorf("Sched.Reservations = %v, want empty for 'reservations: []'", c2.Sched.Reservations)
	}
	if got, want := c2.Sched.Floor(), c2.Sched.ReservationFloor; got != want {
		t.Errorf("Floor() = %d, want ReservationFloor %d with an empty list", got, c2.Sched.ReservationFloor)
	}
	if err := c2.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for 'reservations: []'", err)
	}
}

// TestPreemptDefaults (card M5.3a): the anti-thrash numbers default to a
// gap of 20 (a chat at 90 may preempt a build at 50 or a fix at 70, never
// a chat), a 30s minimum run, and at most 3 non-reserved preemptions per
// slot in any 10 minutes.
func TestPreemptDefaults(t *testing.T) {
	c := Default()
	if got, want := c.Sched.PriorityGap, 20; got != want {
		t.Errorf("Sched.PriorityGap = %d, want %d", got, want)
	}
	if got, want := c.Sched.MinRunMs, 30000; got != want {
		t.Errorf("Sched.MinRunMs = %d, want %d", got, want)
	}
	if got, want := c.Sched.SwapBudget, 3; got != want {
		t.Errorf("Sched.SwapBudget = %d, want %d", got, want)
	}
	if got, want := c.Sched.SwapWindowMs, 600000; got != want {
		t.Errorf("Sched.SwapWindowMs = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with preempt keys does not validate: %v", err)
	}
}

func TestPreemptValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		key    string
	}{
		{"priority_gap 0", func(c *Config) { c.Sched.PriorityGap = 0 }, "sched.priority_gap"},
		{"min_run_ms -1", func(c *Config) { c.Sched.MinRunMs = -1 }, "sched.min_run_ms"},
		{"swap_budget -1", func(c *Config) { c.Sched.SwapBudget = -1 }, "sched.swap_budget"},
		{"swap_window_ms 0", func(c *Config) { c.Sched.SwapWindowMs = 0 }, "sched.swap_window_ms"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("Validate() = %v, want an error naming %s", err, tc.key)
			}
		})
	}
}

// TestPreemptZeroBudgetAllowed (card M5.3a): zero is legal for swap_budget
// (no non-reserved preemption at all) and min_run_ms (preempt immediately).
func TestPreemptZeroBudgetAllowed(t *testing.T) {
	c := Default()
	c.Sched.SwapBudget = 0
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() with swap_budget 0 = %v, want nil (0 disables non-reserved preemption)", err)
	}
	c2 := Default()
	c2.Sched.MinRunMs = 0
	if err := c2.Validate(); err != nil {
		t.Errorf("Validate() with min_run_ms 0 = %v, want nil", err)
	}
}

// TestPreemptOverlayKeepsOthers (card M5.3a): a file that sets only
// priority_gap keeps the other three anti-thrash keys at their defaults.
func TestPreemptOverlayKeepsOthers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("sched:\n  priority_gap: 10\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Sched.PriorityGap, 10; got != want {
		t.Errorf("PriorityGap = %d, want %d", got, want)
	}
	if got, want := c.Sched.MinRunMs, 30000; got != want {
		t.Errorf("MinRunMs = %d, want %d (a file that sets one key keeps the others)", got, want)
	}
	if got, want := c.Sched.SwapBudget, 3; got != want {
		t.Errorf("SwapBudget = %d, want %d", got, want)
	}
	if got, want := c.Sched.SwapWindowMs, 600000; got != want {
		t.Errorf("SwapWindowMs = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a partial preempt overlay", err)
	}
}

// TestContextDefaults (card M5.4a): the context budget is on by default —
// the brain runs --kv-unified, so all slots share one pool of 131072
// tokens (the engine's --ctx-size), with a 4096-token safety margin that
// is never handed out and an 8192-token reserve a tick may add.
func TestContextDefaults(t *testing.T) {
	c := Default()
	if got, want := c.Sched.SharedContext, true; got != want {
		t.Errorf("Sched.SharedContext = %v, want %v", got, want)
	}
	if got, want := c.Sched.ContextTokens, 131072; got != want {
		t.Errorf("Sched.ContextTokens = %d, want %d", got, want)
	}
	if got, want := c.Sched.ContextHeadroom, 4096; got != want {
		t.Errorf("Sched.ContextHeadroom = %d, want %d", got, want)
	}
	if got, want := c.Sched.ReplyReserve, 8192; got != want {
		t.Errorf("Sched.ReplyReserve = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with context keys does not validate: %v", err)
	}
}

// TestContextValidateRejects (card M5.4a): the budget numbers must be
// sane whether or not the budget is on.
func TestContextValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		key    string
	}{
		{"context_tokens 0", func(c *Config) { c.Sched.ContextTokens = 0 }, "sched.context_tokens"},
		{"context_headroom -1", func(c *Config) { c.Sched.ContextHeadroom = -1 }, "sched.context_headroom"},
		{"context_headroom == context_tokens", func(c *Config) { c.Sched.ContextHeadroom = 131072 }, "sched.context_headroom"},
		{"reply_reserve -1", func(c *Config) { c.Sched.ReplyReserve = -1 }, "sched.reply_reserve"},
		{"reply_reserve too big", func(c *Config) { c.Sched.ReplyReserve = 131072 - 4096 + 1 }, "sched.reply_reserve"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("Validate() = %v, want an error naming %s", err, tc.key)
			}
		})
	}
}

// TestContextUnsharedLegal (card M5.4a): shared_context: false turns the
// budget off and is legal; the numbers are still checked, so a file that
// only flips the flag keeps the default numbers and validates.
func TestContextUnsharedLegal(t *testing.T) {
	c := Default()
	c.Sched.SharedContext = false
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() with shared_context false = %v, want nil", err)
	}
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("sched:\n  shared_context: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if c2.Sched.SharedContext {
		t.Errorf("SharedContext = true after a file sets it false")
	}
	if got, want := c2.Sched.ContextTokens, 131072; got != want {
		t.Errorf("ContextTokens = %d, want %d (a file that flips the flag keeps the other keys)", got, want)
	}
	if err := c2.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for an unshared config", err)
	}
}

// TestContextOverlayKeepsOthers (card M5.4a): a file that sets only
// reply_reserve keeps the other three budget keys and the M5.1..M5.3
// keys at their defaults.
func TestContextOverlayKeepsOthers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("sched:\n  reply_reserve: 4000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Sched.ReplyReserve, 4000; got != want {
		t.Errorf("ReplyReserve = %d, want %d", got, want)
	}
	if got, want := c.Sched.SharedContext, true; got != want {
		t.Errorf("SharedContext = %v, want %v", got, want)
	}
	if got, want := c.Sched.ContextTokens, 131072; got != want {
		t.Errorf("ContextTokens = %d, want %d", got, want)
	}
	if got, want := c.Sched.ContextHeadroom, 4096; got != want {
		t.Errorf("ContextHeadroom = %d, want %d", got, want)
	}
	// The M5.1..M5.3 keys stay.
	if got, want := c.Sched.Slots, 2; got != want {
		t.Errorf("Slots = %d, want %d", got, want)
	}
	if got, want := c.Sched.PriorityGap, 20; got != want {
		t.Errorf("PriorityGap = %d, want %d", got, want)
	}
	if got, want := c.Sched.MinRunMs, 30000; got != want {
		t.Errorf("MinRunMs = %d, want %d", got, want)
	}
	if got, want := c.Sched.SwapBudget, 3; got != want {
		t.Errorf("SwapBudget = %d, want %d", got, want)
	}
	if got, want := c.Sched.SwapWindowMs, 600000; got != want {
		t.Errorf("SwapWindowMs = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a partial context overlay", err)
	}
}

// TestChatDefaults (card M5.5a): the chat path keys default to the
// reserved slot 1, a 15s wait before the API answers 503, a 1024-token
// reply cap and a 256 KiB request body cap.
func TestChatDefaults(t *testing.T) {
	c := Default()
	if got, want := c.ChatSlot, 1; got != want {
		t.Errorf("ChatSlot = %d, want %d", got, want)
	}
	if got, want := c.ChatWaitMs, 15000; got != want {
		t.Errorf("ChatWaitMs = %d, want %d", got, want)
	}
	if got, want := c.ChatMaxTokens, 1024; got != want {
		t.Errorf("ChatMaxTokens = %d, want %d", got, want)
	}
	if got, want := c.ChatMaxPromptBytes, 262144; got != want {
		t.Errorf("ChatMaxPromptBytes = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with chat keys does not validate: %v", err)
	}
}

// TestChatValidateRejects (card M5.5a): each chat key is checked and the
// error names it. chat_slot must name a real slot, but only when there is
// more than one — a one-slot box has chat share slot 0.
func TestChatValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		key    string
	}{
		{"chat_slot -1", func(c *Config) { c.ChatSlot = -1 }, "chat_slot"},
		{"chat_slot not in slots", func(c *Config) {
			c.Slots = []int{0, 1}
			c.ChatSlot = 5
		}, "chat_slot"},
		{"chat_wait_ms -1", func(c *Config) { c.ChatWaitMs = -1 }, "chat_wait_ms"},
		{"chat_max_tokens 0", func(c *Config) { c.ChatMaxTokens = 0 }, "chat_max_tokens"},
		{"chat_max_prompt_bytes 10", func(c *Config) { c.ChatMaxPromptBytes = 10 }, "chat_max_prompt_bytes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("Validate() = %v, want an error naming %s", err, tc.key)
			}
		})
	}
}

// TestChatSingleSlotIgnoresChatSlot (card M5.5a): with one slot there is
// no reserved slot to point at — chat shares slot 0, so chat_slot is
// ignored, not rejected. Default() itself is the case: Slots [0] with
// ChatSlot 1 must validate.
func TestChatSingleSlotIgnoresChatSlot(t *testing.T) {
	c := Default()
	if !reflect.DeepEqual(c.Slots, []int{0}) || c.ChatSlot != 1 {
		t.Fatalf("Default() = Slots %v ChatSlot %d, want Slots [0] ChatSlot 1", c.Slots, c.ChatSlot)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() with one slot and chat_slot 1 = %v, want nil (chat shares slot 0)", err)
	}
}

// TestChatOverlayKeepsOthers (card M5.5a): a file that sets only
// chat_wait_ms keeps the other chat keys and the M5.1..M5.4 keys at
// their defaults.
func TestChatOverlayKeepsOthers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("chat_wait_ms: 5000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.ChatWaitMs, 5000; got != want {
		t.Errorf("ChatWaitMs = %d, want %d", got, want)
	}
	if got, want := c.ChatSlot, 1; got != want {
		t.Errorf("ChatSlot = %d, want %d (a file that sets one chat key keeps the others)", got, want)
	}
	if got, want := c.ChatMaxTokens, 1024; got != want {
		t.Errorf("ChatMaxTokens = %d, want %d", got, want)
	}
	if got, want := c.ChatMaxPromptBytes, 262144; got != want {
		t.Errorf("ChatMaxPromptBytes = %d, want %d", got, want)
	}
	// The M5.1..M5.4 keys stay.
	if got, want := c.Sched.Slots, 2; got != want {
		t.Errorf("Sched.Slots = %d, want %d", got, want)
	}
	if got, want := c.Sched.PriorityGap, 20; got != want {
		t.Errorf("Sched.PriorityGap = %d, want %d", got, want)
	}
	if got, want := c.Sched.MinRunMs, 30000; got != want {
		t.Errorf("Sched.MinRunMs = %d, want %d", got, want)
	}
	if got, want := c.Sched.SwapBudget, 3; got != want {
		t.Errorf("Sched.SwapBudget = %d, want %d", got, want)
	}
	if got, want := c.Sched.SwapWindowMs, 600000; got != want {
		t.Errorf("Sched.SwapWindowMs = %d, want %d", got, want)
	}
	if got, want := c.Sched.ContextTokens, 131072; got != want {
		t.Errorf("Sched.ContextTokens = %d, want %d", got, want)
	}
	if got, want := c.Sched.ContextHeadroom, 4096; got != want {
		t.Errorf("Sched.ContextHeadroom = %d, want %d", got, want)
	}
	if got, want := c.Sched.ReplyReserve, 8192; got != want {
		t.Errorf("Sched.ReplyReserve = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a partial chat overlay", err)
	}
}

// TestSuspendGraceDefault (card M6.2a): the suspend grace is 30s — a
// running tick may finish within 30s of a suspend request before the
// suspend preempts it.
func TestSuspendGraceDefault(t *testing.T) {
	c := Default()
	if got, want := c.SuspendGraceMs, 30000; got != want {
		t.Errorf("SuspendGraceMs = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with the suspend grace does not validate: %v", err)
	}
}

// TestSuspendGraceRejectsNegative (card M6.2a): a negative grace is an
// error naming suspend_grace_ms.
func TestSuspendGraceRejectsNegative(t *testing.T) {
	c := Default()
	c.SuspendGraceMs = -1
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "suspend_grace_ms") {
		t.Errorf("Validate() = %v, want an error naming suspend_grace_ms", err)
	}
}

// TestSuspendGraceZeroLegal (card M6.2a): 0 is legal — preempt at once.
func TestSuspendGraceZeroLegal(t *testing.T) {
	c := Default()
	c.SuspendGraceMs = 0
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() with suspend_grace_ms 0 = %v, want nil (0 preempts at once)", err)
	}
}

// TestSuspendGraceFromYAML (card M6.2a): a document with
// suspend_grace_ms: 5000 loads as 5000.
func TestSuspendGraceFromYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("suspend_grace_ms: 5000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.SuspendGraceMs, 5000; got != want {
		t.Errorf("SuspendGraceMs = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for the suspend grace overlay", err)
	}
}

// TestSnapshotDefaultsOff (card M7.1a): snapshot tiering is off by default
// — no durable dir, a 64-deep write-behind queue, and Default() stays valid.
func TestSnapshotDefaultsOff(t *testing.T) {
	c := Default()
	if got, want := c.Snapshot.DiskDir, ""; got != want {
		t.Errorf("Snapshot.DiskDir = %q, want %q (tiering off by default)", got, want)
	}
	if got, want := c.Snapshot.WriteBehindQueue, 64; got != want {
		t.Errorf("Snapshot.WriteBehindQueue = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with snapshot keys does not validate: %v", err)
	}
}

// TestSnapshotOverlay (card M7.1a): a file that sets only
// snapshot.disk_dir loads it and keeps the write-behind queue at its
// default.
func TestSnapshotOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("snapshot:\n  disk_dir: /x/y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Snapshot.DiskDir, "/x/y"; got != want {
		t.Errorf("Snapshot.DiskDir = %q, want %q", got, want)
	}
	if got, want := c.Snapshot.WriteBehindQueue, 64; got != want {
		t.Errorf("Snapshot.WriteBehindQueue = %d, want %d (a file that sets one key keeps the other)", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a snapshot overlay", err)
	}
}

// TestSnapshotValidateRejects (card M7.1a): the write-behind queue must be
// at least 1, and a set disk_dir must be an absolute path and a different
// directory from the RAM slot dir — each error names its key.
func TestSnapshotValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		key    string
	}{
		{"relative disk_dir", func(c *Config) { c.Snapshot.DiskDir = "relative/path" }, "snapshot.disk_dir"},
		{"disk_dir equals slot_dir (trailing slash)", func(c *Config) {
			c.Snapshot.DiskDir = Default().Engine.SlotDir + "/"
		}, "snapshot.disk_dir"},
		{"write_behind_queue 0", func(c *Config) { c.Snapshot.WriteBehindQueue = 0 }, "snapshot.write_behind_queue"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("Validate() = %v, want an error naming %s", err, tc.key)
			}
		})
	}
}

// TestSnapshotYAMLShowsKeys (card M7.1a): the rendered config carries both
// snapshot keys.
func TestSnapshotYAMLShowsKeys(t *testing.T) {
	out := Default().YAML()
	for _, key := range []string{"disk_dir", "write_behind_queue"} {
		if !strings.Contains(out, key) {
			t.Errorf("YAML() does not contain %q:\n%s", key, out)
		}
	}
}

// TestSnapshotRamCapDefault (card m7-2a): the RAM cap defaults to 8 GiB and
// Default() stays valid.
func TestSnapshotRamCapDefault(t *testing.T) {
	c := Default()
	if got, want := c.Snapshot.RamCapMB, 8192; got != want {
		t.Errorf("Snapshot.RamCapMB = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with the RAM cap does not validate: %v", err)
	}
}

// TestSnapshotRamCapOverlay (card m7-2a): a file that sets only
// snapshot.ram_cap_mb loads it and keeps the other snapshot keys at their
// defaults.
func TestSnapshotRamCapOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("snapshot:\n  ram_cap_mb: 100\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Snapshot.RamCapMB, 100; got != want {
		t.Errorf("Snapshot.RamCapMB = %d, want %d", got, want)
	}
	if got, want := c.Snapshot.DiskDir, ""; got != want {
		t.Errorf("Snapshot.DiskDir = %q, want %q (a file that sets one key keeps the others)", got, want)
	}
	if got, want := c.Snapshot.WriteBehindQueue, 64; got != want {
		t.Errorf("Snapshot.WriteBehindQueue = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a RAM cap overlay", err)
	}
}

// TestSnapshotRamCapZero (card m7-2a): an explicit 0 loads and is legal —
// it means no cap.
func TestSnapshotRamCapZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("snapshot:\n  ram_cap_mb: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Snapshot.RamCapMB, 0; got != want {
		t.Errorf("Snapshot.RamCapMB = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a zero RAM cap (no cap)", err)
	}
}

// TestSnapshotRamCapNegative (card m7-2a): a negative cap is refused and
// the error names the key.
func TestSnapshotRamCapNegative(t *testing.T) {
	c := Default()
	c.Snapshot.RamCapMB = -1
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "snapshot.ram_cap_mb") {
		t.Errorf("Validate() = %v, want an error naming snapshot.ram_cap_mb", err)
	}
}

// TestMemoryCapDefault (card M7.3a): the unified RAM budget defaults to
// 32 GiB with weight locking on, and Default() stays valid.
func TestMemoryCapDefault(t *testing.T) {
	c := Default()
	if got, want := c.Memory.CapMB, 32768; got != want {
		t.Errorf("Memory.CapMB = %d, want %d", got, want)
	}
	if got, want := c.Memory.LockWeights, true; got != want {
		t.Errorf("Memory.LockWeights = %v, want %v", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with the memory budget does not validate: %v", err)
	}
}

// TestMemoryCapOverlay (card M7.3a): a file that sets both memory keys
// loads them, and the other sections keep their defaults.
func TestMemoryCapOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("memory:\n  cap_mb: 100\n  lock_weights: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Memory.CapMB, 100; got != want {
		t.Errorf("Memory.CapMB = %d, want %d", got, want)
	}
	if got, want := c.Memory.LockWeights, false; got != want {
		t.Errorf("Memory.LockWeights = %v, want %v", got, want)
	}
	// The other sections keep their defaults.
	if got, want := c.Snapshot.RamCapMB, 8192; got != want {
		t.Errorf("Snapshot.RamCapMB = %d, want %d (a memory file keeps the other sections)", got, want)
	}
	if got, want := c.Sched.Slots, 2; got != want {
		t.Errorf("Sched.Slots = %d, want %d (a memory file keeps the other sections)", got, want)
	}
	if got, want := c.Engine.URL, Default().Engine.URL; got != want {
		t.Errorf("Engine.URL = %q, want the default %q", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a memory overlay", err)
	}
}

// TestMemoryCapZero (card M7.3a): an explicit 0 loads and is legal — it
// means no cap.
func TestMemoryCapZero(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("memory:\n  cap_mb: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Memory.CapMB, 0; got != want {
		t.Errorf("Memory.CapMB = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for a zero cap (no cap)", err)
	}
}

// TestMemoryCapNegative (card M7.3a): a negative cap is refused and the
// error names the key.
func TestMemoryCapNegative(t *testing.T) {
	c := Default()
	c.Memory.CapMB = -1
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "memory.cap_mb") {
		t.Errorf("Validate() = %v, want an error naming memory.cap_mb", err)
	}
}

// TestErrorSideTaskConfig (card m8-2a, M8.2): Default carries the three
// error side-task knobs and validates; a YAML that sets all three
// round-trips them; Validate rejects an unknown on_error (naming the
// value) and an error_repeat of 0 (naming the key).
func TestErrorSideTaskConfig(t *testing.T) {
	c := Default()
	if got, want := c.OnError, "side_task"; got != want {
		t.Errorf("OnError = %q, want %q", got, want)
	}
	if got, want := c.ErrorInlineBytes, 2048; got != want {
		t.Errorf("ErrorInlineBytes = %d, want %d", got, want)
	}
	if got, want := c.ErrorRepeat, 2; got != want {
		t.Errorf("ErrorRepeat = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with the error side-task knobs does not validate: %v", err)
	}

	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("on_error: off\nerror_inline_bytes: 4096\nerror_repeat: 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.OnError, "off"; got != want {
		t.Errorf("OnError = %q, want %q", got, want)
	}
	if got, want := c.ErrorInlineBytes, 4096; got != want {
		t.Errorf("ErrorInlineBytes = %d, want %d", got, want)
	}
	if got, want := c.ErrorRepeat, 3; got != want {
		t.Errorf("ErrorRepeat = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for the error side-task overlay", err)
	}

	bad := Default()
	bad.OnError = "bogus"
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Errorf("Validate() with on_error bogus = %v, want an error naming the value", err)
	}
	bad = Default()
	bad.ErrorRepeat = 0
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "error_repeat") {
		t.Errorf("Validate() with error_repeat 0 = %v, want an error naming error_repeat", err)
	}
}

// TestCompactionConfig (card m8-3a, M8.3): Default leaves compaction off
// (compact_at 0) with a 30-message keep window; a YAML that sets both
// round-trips them; an explicit compact_at: 0 stays off; each negative
// value is rejected naming the key.
func TestCompactionConfig(t *testing.T) {
	c := Default()
	if got, want := c.CompactAt, 0; got != want {
		t.Errorf("CompactAt = %d, want %d (compaction off by default)", got, want)
	}
	if got, want := c.CompactKeep, 30; got != want {
		t.Errorf("CompactKeep = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with the compaction keys does not validate: %v", err)
	}

	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("compact_at: 100000\ncompact_keep: 40\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.CompactAt, 100000; got != want {
		t.Errorf("CompactAt = %d, want %d", got, want)
	}
	if got, want := c.CompactKeep, 40; got != want {
		t.Errorf("CompactKeep = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for the compaction overlay", err)
	}

	// An explicit compact_at: 0 loads and stays off; compact_keep keeps
	// its default when the file does not set it.
	path2 := filepath.Join(t.TempDir(), "loopd2.yaml")
	if err := os.WriteFile(path2, []byte("compact_at: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2, err := Load(path2)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c2.CompactAt, 0; got != want {
		t.Errorf("CompactAt = %d, want %d (an explicit 0 stays off)", got, want)
	}
	if got, want := c2.CompactKeep, 30; got != want {
		t.Errorf("CompactKeep = %d, want %d (a file that sets one key keeps the other)", got, want)
	}
	if err := c2.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for an explicit zero compact_at", err)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
		key    string
	}{
		{"compact_at -1", func(c *Config) { c.CompactAt = -1 }, "compact_at"},
		{"compact_keep -1", func(c *Config) { c.CompactKeep = -1 }, "compact_keep"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("Validate() = %v, want an error naming %s", err, tc.key)
			}
		})
	}
}

// TestHeartbeatAndGPULeaseDefaults (card m8-4a, M8.4): an op may stay
// silent for 5 minutes before it is hung, and one NeedsGPU op may hold
// the ledger lease at a time.
func TestHeartbeatAndGPULeaseDefaults(t *testing.T) {
	c := Default()
	if got, want := c.HeartbeatSilence, 5*time.Minute; got != want {
		t.Errorf("HeartbeatSilence = %v, want %v", got, want)
	}
	if got, want := c.GPULeaseCapacity, 1; got != want {
		t.Errorf("GPULeaseCapacity = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with the M8.4 knobs does not validate: %v", err)
	}
}

// TestHeartbeatAndGPULeaseZeroLegal (card m8-4a, M8.4): 0 is legal for
// both knobs — the heartbeat watchdog is off and NeedsGPU ops take no
// ledger lease.
func TestHeartbeatAndGPULeaseZeroLegal(t *testing.T) {
	c := Default()
	c.HeartbeatSilence = 0
	c.GPULeaseCapacity = 0
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() with heartbeat_silence 0 and gpu_lease_capacity 0 = %v, want nil", err)
	}
}

// TestHeartbeatAndGPULeaseNegativeRejected (card m8-4a, M8.4): a negative
// value for either knob is an error naming the key.
func TestHeartbeatAndGPULeaseNegativeRejected(t *testing.T) {
	c := Default()
	c.HeartbeatSilence = -time.Second
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "heartbeat_silence") {
		t.Errorf("Validate() = %v, want an error naming heartbeat_silence", err)
	}
	c2 := Default()
	c2.GPULeaseCapacity = -1
	err = c2.Validate()
	if err == nil || !strings.Contains(err.Error(), "gpu_lease_capacity") {
		t.Errorf("Validate() = %v, want an error naming gpu_lease_capacity", err)
	}
}

// TestHeartbeatAndGPULeaseFromYAML (card m8-4a, M8.4): a document with
// both keys loads them — the silence as a Go duration string — and an
// explicit heartbeat_silence: 0s loads zero, which validates.
func TestHeartbeatAndGPULeaseFromYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("heartbeat_silence: 10m\ngpu_lease_capacity: 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.HeartbeatSilence, 10*time.Minute; got != want {
		t.Errorf("HeartbeatSilence = %v, want %v", got, want)
	}
	if got, want := c.GPULeaseCapacity, 2; got != want {
		t.Errorf("GPULeaseCapacity = %d, want %d", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for the M8.4 overlay", err)
	}

	path2 := filepath.Join(t.TempDir(), "loopd2.yaml")
	if err := os.WriteFile(path2, []byte("heartbeat_silence: 0s\ngpu_lease_capacity: 0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2, err := Load(path2)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if c2.HeartbeatSilence != 0 {
		t.Errorf("HeartbeatSilence = %v, want 0 (an explicit 0s is the watchdog off)", c2.HeartbeatSilence)
	}
	if c2.GPULeaseCapacity != 0 {
		t.Errorf("GPULeaseCapacity = %d, want 0 (no lease)", c2.GPULeaseCapacity)
	}
	if err := c2.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil for explicit zero M8.4 keys", err)
	}
}

// TestRepoMapDefaults (card m8-6f): the repo_map section defaults to
// enabled with a 2000-token brief budget and no explicit cache dir —
// absent from the file, the defaults survive Load.
func TestRepoMapDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err != nil {
		t.Fatalf("Load(missing) = %v", err)
	}
	if !c.RepoMap.Enabled {
		t.Error("RepoMap.Enabled = false, want the default true")
	}
	if got, want := c.RepoMap.BriefTokens, 2000; got != want {
		t.Errorf("RepoMap.BriefTokens = %d, want %d", got, want)
	}
	if c.RepoMap.CacheDir != "" {
		t.Errorf("RepoMap.CacheDir = %q, want empty", c.RepoMap.CacheDir)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with repo_map keys does not validate: %v", err)
	}
}

// TestRepoMapYAML (card m8-6f): a file that sets the section lands on
// the fields, and a partial section only overrides the keys it names.
func TestRepoMapYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte("repo_map:\n  enabled: false\n  brief_tokens: 1000\n  cache_dir: /x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if c.RepoMap.Enabled {
		t.Error("RepoMap.Enabled = true, want false (the file's repo_map.enabled)")
	}
	if got, want := c.RepoMap.BriefTokens, 1000; got != want {
		t.Errorf("RepoMap.BriefTokens = %d, want %d (the file's brief_tokens)", got, want)
	}
	if got, want := c.RepoMap.CacheDir, "/x"; got != want {
		t.Errorf("RepoMap.CacheDir = %q, want %q", got, want)
	}
	// A partial section keeps the default for the key it does not name.
	path2 := filepath.Join(t.TempDir(), "loopd2.yaml")
	if err := os.WriteFile(path2, []byte("repo_map:\n  brief_tokens: 500\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2, err := Load(path2)
	if err != nil {
		t.Fatalf("Load(partial) = %v", err)
	}
	if !c2.RepoMap.Enabled {
		t.Error("RepoMap.Enabled = false, want the default true (the file did not set it)")
	}
	if got, want := c2.RepoMap.BriefTokens, 500; got != want {
		t.Errorf("RepoMap.BriefTokens = %d, want %d", got, want)
	}
}

// TestRoutesDefaultNone (card m9-4a): the routing table is empty by
// default — work with no owner rule falls through to the keyword
// classifier and the brain call, and Default() still validates.
func TestRoutesDefaultNone(t *testing.T) {
	c := Default()
	if c.Routes != nil {
		t.Errorf("Default().Routes = %v, want nil", c.Routes)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() does not validate: %v", err)
	}
	// A missing file keeps it empty too.
	got, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err != nil {
		t.Fatalf("Load(missing) = %v", err)
	}
	if len(got.Routes) != 0 {
		t.Errorf("Routes = %v, want empty", got.Routes)
	}
}

// TestRoutesFromYAML (card m9-4a): a file's routes: list lands on the
// fields — one rule matching on tags and one on keywords, in file order.
func TestRoutesFromYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	body := `routes:
  - tags: [photo]
    capability: image.generate
    class: background
    priority: 40
  - keywords: [transcribe, audio]
    capability: audio.transcribe
    model: whisper-large
    class: fix
    priority: 100
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	want := []Route{
		{
			Tags:       []string{"photo"},
			Capability: "image.generate",
			Class:      "background",
			Priority:   40,
		},
		{
			Keywords:   []string{"transcribe", "audio"},
			Capability: "audio.transcribe",
			Model:      "whisper-large",
			Class:      "fix",
			Priority:   100,
		},
	}
	if !reflect.DeepEqual(c.Routes, want) {
		t.Errorf("Routes = %#v,\n want %#v", c.Routes, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("a config with valid routes does not validate: %v", err)
	}
}

// TestRoutesValidateRejects (card m9-4a): a rule with nothing to match on
// is rejected (it would match every job), and so is one that names a class
// outside the three the queue knows. A rule with no action field at all is
// fine — it fires on its tags and leaves the decision alone.
func TestRoutesValidateRejects(t *testing.T) {
	base := Default
	tests := []struct {
		name   string
		routes []Route
		want   string
	}{
		{
			name:   "no match fields",
			routes: []Route{{Capability: "image.generate"}},
			want:   "routes[0]",
		},
		{
			name:   "empty tags and keywords lists",
			routes: []Route{{Tags: []string{}, Keywords: []string{}, Model: "brain"}},
			want:   "routes[0]",
		},
		{
			name:   "unknown class",
			routes: []Route{{Tags: []string{"x"}, Class: "urgent"}},
			want:   "routes[0].class",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			c.Routes = tc.routes
			err := c.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want an error naming %s", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Validate() = %v, want it to name %s", err, tc.want)
			}
		})
	}
	// Legal: tags only, no action fields.
	c := base()
	c.Routes = []Route{{Tags: []string{"photo"}}}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil (a tag-only rule with no action)", err)
	}
}

// TestRoutesYAMLRoundTrip (card m9-4a): the table renders back out, so a
// config written by the runtime keeps its rules.
func TestRoutesYAMLRoundTrip(t *testing.T) {
	c := Default()
	c.Routes = []Route{{Tags: []string{"photo"}, Capability: "image.generate"}}
	out := c.YAML()
	if !strings.Contains(out, "routes:") || !strings.Contains(out, "image.generate") {
		t.Errorf("YAML() does not show the routes table:\n%s", out)
	}
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load(YAML()) = %v", err)
	}
	if len(got.Routes) != 1 {
		t.Fatalf("Routes after a round trip = %#v, want one rule", got.Routes)
	}
	r := got.Routes[0]
	if !reflect.DeepEqual(r.Tags, []string{"photo"}) || r.Capability != "image.generate" {
		t.Errorf("Routes after a round trip = %#v, want tags [photo] and capability image.generate", r)
	}
}

// TestMCPDefaultNoServers (card m9-5b): the default config has no mcp
// servers, and a missing file keeps it that way.
func TestMCPDefaultNoServers(t *testing.T) {
	c := Default()
	if c.MCP.Servers != nil {
		t.Errorf("Default().MCP.Servers = %v, want nil", c.MCP.Servers)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() does not validate: %v", err)
	}
	got, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err != nil {
		t.Fatalf("Load(missing) = %v", err)
	}
	if len(got.MCP.Servers) != 0 {
		t.Errorf("MCP.Servers = %v, want empty", got.MCP.Servers)
	}
}

// TestMCPFromYAML (card m9-5b): a file's mcp.servers list lands on the
// fields — two servers, the second with args and env, in file order.
func TestMCPFromYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	body := `mcp:
  servers:
    - name: files
      command: mcp-server-files
    - name: search_2
      command: npx
      args: ["-y", "@modelcontextprotocol/server-memory"]
      env:
        - MEM_PATH=/var/lib/jarvis/mem.db
        - LOG_LEVEL=info
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	want := []MCPServer{
		{Name: "files", Command: "mcp-server-files"},
		{
			Name:    "search_2",
			Command: "npx",
			Args:    []string{"-y", "@modelcontextprotocol/server-memory"},
			Env:     []string{"MEM_PATH=/var/lib/jarvis/mem.db", "LOG_LEVEL=info"},
		},
	}
	if !reflect.DeepEqual(c.MCP.Servers, want) {
		t.Errorf("MCP.Servers = %#v,\n want %#v", c.MCP.Servers, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("a config with valid mcp servers does not validate: %v", err)
	}
}

// TestMCPValidateRejects (card m9-5b): a server without a name or without
// a command is rejected, an env entry with no '=' is rejected, and so is a
// name carrying anything but letters, digits, '-' and '_'.
func TestMCPValidateRejects(t *testing.T) {
	base := Default
	tests := []struct {
		name    string
		servers []MCPServer
		want    string
	}{
		{
			name:    "empty name",
			servers: []MCPServer{{Command: "mcp-server"}},
			want:    "mcp.servers[0]",
		},
		{
			name:    "empty command",
			servers: []MCPServer{{Name: "files"}},
			want:    "mcp.servers[0]",
		},
		{
			name:    "env entry without '='",
			servers: []MCPServer{{Name: "files", Command: "mcp-server", Env: []string{"MEM_PATH"}}},
			want:    "mcp.servers[0].env[0]",
		},
		{
			name:    "name with a space",
			servers: []MCPServer{{Name: "my server", Command: "mcp-server"}},
			want:    "mcp.servers[0].name",
		},
		{
			name:    "name with a dot",
			servers: []MCPServer{{Name: "server.name", Command: "mcp-server"}},
			want:    "mcp.servers[0].name",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			c.MCP.Servers = tc.servers
			err := c.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want an error naming %s", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Validate() = %v, want it to name %s", err, tc.want)
			}
		})
	}
	// Legal: the full shape, plus names made only of the allowed characters.
	c := base()
	c.MCP.Servers = []MCPServer{
		{Name: "files", Command: "mcp-server"},
		{Name: "search-2_x9", Command: "npx", Args: []string{"-y"}, Env: []string{"K=V"}},
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
}

// TestReviewDefaults (card l1-1-config): the review loop is off by
// default — no review model, two rounds, no secondary engines — and the
// defaults validate.
func TestReviewDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "does-not-exist.yaml"))
	if err != nil {
		t.Fatalf("Load(missing) = %v", err)
	}
	if c.ReviewEnabled {
		t.Error("ReviewEnabled = true, want false by default")
	}
	if c.ReviewModel != "" {
		t.Errorf("ReviewModel = %q, want empty by default", c.ReviewModel)
	}
	if got, want := c.ReviewMaxRounds, 2; got != want {
		t.Errorf("ReviewMaxRounds = %d, want %d", got, want)
	}
	if len(c.Engines) != 0 {
		t.Errorf("Engines = %v, want empty by default", c.Engines)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Default() with review keys does not validate: %v", err)
	}
}

// TestEnginesAndReviewOverlay (card l1-1-config): a file that sets both
// the engines map and the review keys lands on the fields, and the
// primary engine keys stay untouched (backward compatible).
func TestEnginesAndReviewOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte(
		"review_enabled: true\n"+
			"review_model: igpu\n"+
			"review_max_rounds: 3\n"+
			"engines:\n"+
			"  igpu:\n"+
			"    url: http://127.0.0.1:11435\n"+
			"    slots: [0]\n"+
			"  backup:\n"+
			"    url: http://10.0.0.9:11434\n"+
			"    slots: [0, 1]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if !c.ReviewEnabled {
		t.Error("ReviewEnabled = false, want true (the file's review_enabled)")
	}
	if got, want := c.ReviewModel, "igpu"; got != want {
		t.Errorf("ReviewModel = %q, want %q (the file's review_model)", got, want)
	}
	if got, want := c.ReviewMaxRounds, 3; got != want {
		t.Errorf("ReviewMaxRounds = %d, want %d (the file's review_max_rounds)", got, want)
	}
	if got, want := len(c.Engines), 2; got != want {
		t.Fatalf("len(Engines) = %d, want %d", got, want)
	}
	igpu, ok := c.Engines["igpu"]
	if !ok {
		t.Fatal("Engines[\"igpu\"] missing")
	}
	if got, want := igpu.URL, "http://127.0.0.1:11435"; got != want {
		t.Errorf("Engines[igpu].URL = %q, want %q", got, want)
	}
	if !reflect.DeepEqual(igpu.Slots, []int{0}) {
		t.Errorf("Engines[igpu].Slots = %v, want [0]", igpu.Slots)
	}
	backup, ok := c.Engines["backup"]
	if !ok {
		t.Fatal("Engines[\"backup\"] missing")
	}
	if got, want := backup.URL, "http://10.0.0.9:11434"; got != want {
		t.Errorf("Engines[backup].URL = %q, want %q", got, want)
	}
	if !reflect.DeepEqual(backup.Slots, []int{0, 1}) {
		t.Errorf("Engines[backup].Slots = %v, want [0, 1]", backup.Slots)
	}
	// The primary engine keeps its defaults.
	if got, want := c.Engine.URL, Default().Engine.URL; got != want {
		t.Errorf("Engine.URL = %q, want the untouched default %q", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
}

// TestReviewModelUnknownRejected (card l1-1-config): review_model must
// name an entry of engines — a model no engine carries could never be
// placed, so Validate rejects it.
func TestReviewModelUnknownRejected(t *testing.T) {
	c := Default()
	c.ReviewEnabled = true
	c.ReviewModel = "nope"
	c.Engines = map[string]EngineDef{
		"igpu": {URL: "http://127.0.0.1:11435", Slots: []int{0}},
	}
	err := c.Validate()
	if err == nil {
		t.Fatal("Validate() = nil, want an error for an unknown review_model")
	}
	if !strings.Contains(err.Error(), "review_model") {
		t.Errorf("Validate() = %v, want it to name review_model", err)
	}
	// Legal: review_model names an engines entry.
	c.ReviewModel = "igpu"
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil when review_model names an engine", err)
	}
}

// TestEngineDefValidation (card l1-1-config): every engines entry needs a
// non-empty url and a non-empty slots list; review_max_rounds must be at
// least 1.
func TestEngineDefValidation(t *testing.T) {
	tests := []struct {
		name    string
		engines map[string]EngineDef
		want    string
	}{
		{
			name:    "missing url",
			engines: map[string]EngineDef{"igpu": {Slots: []int{0}}},
			want:    "engines.igpu",
		},
		{
			name:    "empty slots",
			engines: map[string]EngineDef{"igpu": {URL: "http://127.0.0.1:11435"}},
			want:    "engines.igpu",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			c.Engines = tc.engines
			err := c.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want an error naming %s", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Validate() = %v, want it to name %s", err, tc.want)
			}
		})
	}
	// review_max_rounds must be at least 1.
	c := Default()
	c.ReviewMaxRounds = 0
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "review_max_rounds") {
		t.Errorf("Validate() = %v, want an error naming review_max_rounds", err)
	}
	c.ReviewMaxRounds = 1
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil at review_max_rounds 1", err)
	}
}

// TestFixMemoryDefault (card l2-1-config): fix memory is on by default —
// Default() carries it true, a file may switch it off, and a file that
// does not mention the key keeps the true default.
func TestFixMemoryDefault(t *testing.T) {
	if c := Default(); !c.FixMemoryEnabled {
		t.Error("Default().FixMemoryEnabled = false, want true")
	}

	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte(
		"fix_memory_enabled: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if c.FixMemoryEnabled {
		t.Error("FixMemoryEnabled = true, want false (the file's fix_memory_enabled)")
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil (no new fix-memory rules)", err)
	}

	absent := filepath.Join(t.TempDir(), "loopd2.yaml")
	if err := os.WriteFile(absent, []byte(
		"review_enabled: false\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c2, err := Load(absent)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if !c2.FixMemoryEnabled {
		t.Error("FixMemoryEnabled = false, want true (absent key keeps the default)")
	}
}

// TestMoEAndVLLMDefaults (card l3-5-config): the MoE split keys and
// vLLM URL default to zero (no split, no second engine), and the rate
// keys default to 2 tok/s and alpha 0.3.
func TestMoEAndVLLMDefaults(t *testing.T) {
	c := Default()
	if c.Engine.MoEVramMB != 0 || c.Engine.MoERamMB != 0 {
		t.Errorf("Engine MoE split = (%d, %d), want (0, 0) by default", c.Engine.MoEVramMB, c.Engine.MoERamMB)
	}
	if c.Engine.VLLMURL != "" {
		t.Errorf("Engine.VLLMURL = %q, want empty by default", c.Engine.VLLMURL)
	}
	if c.DefaultTPS != 2 {
		t.Errorf("DefaultTPS = %v, want 2", c.DefaultTPS)
	}
	if c.RateAlpha != 0.3 {
		t.Errorf("RateAlpha = %v, want 0.3", c.RateAlpha)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil (defaults are valid)", err)
	}
}

// TestMoEAndVLLMOverlay (card l3-5-config): a file setting the engine
// MoE split, the vLLM URL and both rate keys loads them, leaving the
// other engine keys at their defaults.
func TestMoEAndVLLMOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte(
		"engine:\n  moe_vram_mb: 12288\n  moe_ram_mb: 4096\n  vllm_url: \"http://127.0.0.1:8000\"\ndefault_tps: 4\nrate_alpha: 0.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if c.Engine.MoEVramMB != 12288 || c.Engine.MoERamMB != 4096 {
		t.Errorf("Engine MoE split = (%d, %d), want (12288, 4096)", c.Engine.MoEVramMB, c.Engine.MoERamMB)
	}
	if got, want := c.Engine.VLLMURL, "http://127.0.0.1:8000"; got != want {
		t.Errorf("Engine.VLLMURL = %q, want %q", got, want)
	}
	if c.DefaultTPS != 4 {
		t.Errorf("DefaultTPS = %v, want 4", c.DefaultTPS)
	}
	if c.RateAlpha != 0.5 {
		t.Errorf("RateAlpha = %v, want 0.5", c.RateAlpha)
	}
	if got, want := c.Engine.URL, Default().Engine.URL; got != want {
		t.Errorf("Engine.URL = %q, want the default %q", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
}

// TestVLLMAPIKeyFileOverlay (vllm-backend card): a file setting
// engine.vllm_url and engine.vllm_api_key_file loads both; the key file
// defaults to empty, and Validate rejects a key file set without a URL.
func TestVLLMAPIKeyFileOverlay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "loopd.yaml")
	if err := os.WriteFile(path, []byte(
		"engine:\n  vllm_url: \"http://jarvis-engine:11434\"\n  vllm_api_key_file: \"/var/lib/jarvis/engine/strata-api-key\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load = %v", err)
	}
	if got, want := c.Engine.VLLMURL, "http://jarvis-engine:11434"; got != want {
		t.Errorf("Engine.VLLMURL = %q, want %q", got, want)
	}
	if got, want := c.Engine.VLLMAPIKeyFile, "/var/lib/jarvis/engine/strata-api-key"; got != want {
		t.Errorf("Engine.VLLMAPIKeyFile = %q, want %q", got, want)
	}
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() = %v, want nil", err)
	}
	if got := Default().Engine.VLLMAPIKeyFile; got != "" {
		t.Errorf("Default().Engine.VLLMAPIKeyFile = %q, want empty", got)
	}

	c.Engine.VLLMURL = ""
	if err := c.Validate(); err == nil {
		t.Error("Validate with a key file and no vllm_url: want error, got nil")
	} else if !strings.Contains(err.Error(), "vllm_api_key_file") {
		t.Errorf("Validate error = %v, want it to name vllm_api_key_file", err)
	}
}

// TestRateValidateRejects (card l3-5-config): a negative default_tps and
// a rate_alpha outside (0,1] are rejected; a partial MoE split (one part
// zero) is legal.
func TestRateValidateRejects(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		key    string
	}{
		{"default_tps -1", func(c *Config) { c.DefaultTPS = -1 }, "default_tps"},
		{"rate_alpha 1.5", func(c *Config) { c.RateAlpha = 1.5 }, "rate_alpha"},
		{"rate_alpha -0.1", func(c *Config) { c.RateAlpha = -0.1 }, "rate_alpha"},
		{"moe_vram_mb -1", func(c *Config) { c.Engine.MoEVramMB = -1 }, "moe_vram_mb"},
		{"moe_ram_mb -1", func(c *Config) { c.Engine.MoERamMB = -1 }, "moe_ram_mb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			tc.mutate(&c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("Validate() = %v, want an error naming %s", err, tc.key)
			}
		})
	}
	// One zero = a legal partial split.
	c := Default()
	c.Engine.MoEVramMB = 12288
	c.Engine.MoERamMB = 0
	if err := c.Validate(); err != nil {
		t.Errorf("Validate() with a partial MoE split = %v, want nil", err)
	}
}
