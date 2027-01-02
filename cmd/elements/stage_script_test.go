package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

type fakeScriptBrain struct {
	scenes   []Scene
	rewrites map[string]string
	calls    int
	systems  []string
	users    []string
}

func (f *fakeScriptBrain) AskJSON(_ context.Context, system, user string, out any) error {
	f.calls++
	f.systems = append(f.systems, system)
	f.users = append(f.users, user)
	switch output := out.(type) {
	case *[]Scene:
		*output = append([]Scene(nil), f.scenes...)
		return nil
	case *scriptCheck:
		index := f.calls - 2
		if index < 0 || index >= len(f.scenes) {
			return fmt.Errorf("unexpected script check call %d", f.calls)
		}
		id := fmt.Sprintf("%02d", index+1)
		if rewrite, ok := f.rewrites[id]; ok {
			*output = scriptCheck{Supported: false, Narration: rewrite}
			return nil
		}
		*output = scriptCheck{Supported: true}
		return nil
	default:
		return fmt.Errorf("unexpected script output type %T", out)
	}
}

func scriptTestFacts() []Fact {
	return []Fact{
		{ID: "f1", Claim: "Hydrogen was discovered in 1766.", Year: 1766},
		{ID: "f2", Claim: "Boyle studied flammable gas.", Year: 1660},
	}
}

func scriptTestNarration(words int) string {
	parts := make([]string, words)
	for i := range parts {
		parts[i] = fmt.Sprintf("w%d", i)
	}
	return strings.Join(parts, " ") + "."
}

func scriptTestScenes(total int) []Scene {
	scenes := make([]Scene, 8)
	base, extra := total/8, total%8
	for i := range scenes {
		words := base
		if i < extra {
			words++
		}
		scenes[i] = Scene{
			ID:        fmt.Sprintf("%02d", i+1),
			Narration: scriptTestNarration(words),
			FactIDs:   []string{"f1"},
		}
	}
	return scenes
}

func scriptTestEpisode(t *testing.T) *Episode {
	t.Helper()
	t.Setenv("ELEMENTS_DIR", t.TempDir())
	e, err := OpenEpisode("hydrogen")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(scriptTestFacts())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Path("facts.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

func installScriptFake(t *testing.T, brain *fakeScriptBrain) {
	t.Helper()
	old := newScriptBrain
	t.Cleanup(func() { newScriptBrain = old })
	newScriptBrain = func() scriptBrain { return brain }
}

func TestScript(t *testing.T) {
	t.Run("sentence counting protects abbreviations and decimals", func(t *testing.T) {
		cases := []struct {
			text string
			want int
		}{
			{"Dr. Boyle had a hunch. It bubbled.", 2},
			{"The reading was 3.14. It rose.", 2},
			{"Mr. Smith left. Mrs. Jones stayed.", 2},
			{"St. John arrived. It worked.", 2},
			{"It happened ca. 1900. Then it stopped.", 2},
			{"One! Two? Three.", 3},
			{"No punctuation", 0},
		}
		for _, tc := range cases {
			if got := sentenceCount(tc.text); got != tc.want {
				t.Errorf("sentenceCount(%q) = %d, want %d", tc.text, got, tc.want)
			}
		}
	})

	t.Run("validation rejects invalid scripts", func(t *testing.T) {
		facts := scriptTestFacts()
		scenes := scriptTestScenes(145)
		if err := validateScript(scenes[:7], facts); err == nil {
			t.Fatal("seven scenes were accepted")
		}

		threeSentences := scriptTestScenes(145)
		threeSentences[0].Narration = "One. Two. Three."
		if err := validateScript(threeSentences, facts); err == nil || !strings.Contains(err.Error(), "sentences") {
			t.Fatalf("three-sentence scene error = %v", err)
		}

		unknownFact := scriptTestScenes(145)
		unknownFact[0].FactIDs = []string{"missing"}
		if err := validateScript(unknownFact, facts); err == nil || !strings.Contains(err.Error(), "unknown fact") {
			t.Fatalf("unknown fact error = %v", err)
		}

		for _, total := range []int{120, 170} {
			err := validateScript(scriptTestScenes(total), facts)
			want := fmt.Sprintf("script: %d words in total, need 130-160", total)
			if err == nil || err.Error() != want {
				t.Fatalf("word-count error = %v, want %q", err, want)
			}
		}

		empty := scriptTestScenes(145)
		empty[0].Narration = ""
		if err := validateScript(empty, facts); err == nil || !strings.Contains(err.Error(), "empty narration") {
			t.Fatalf("empty narration error = %v", err)
		}
	})

	t.Run("validation accepts eight scenes with 145 words", func(t *testing.T) {
		if err := validateScript(scriptTestScenes(145), scriptTestFacts()); err != nil {
			t.Fatalf("valid script rejected: %v", err)
		}
	})

	t.Run("rewrite changes only unsupported scenes", func(t *testing.T) {
		e := scriptTestEpisode(t)
		scenes := scriptTestScenes(145)
		original := append([]Scene(nil), scenes...)
		rewrite := strings.Replace(scenes[1].Narration, "w0", "changed", 1)
		brain := &fakeScriptBrain{
			scenes:   scenes,
			rewrites: map[string]string{"02": rewrite},
		}
		installScriptFake(t, brain)

		if err := runScript(context.Background(), e); err != nil {
			t.Fatalf("runScript: %v", err)
		}
		if brain.calls != 9 {
			t.Fatalf("brain calls = %d, want one script call and eight checks", brain.calls)
		}
		if brain.systems[0] != scriptSystemPrompt {
			t.Fatalf("initial system prompt = %q", brain.systems[0])
		}
		for _, system := range brain.systems[1:] {
			if system != scriptCheckSystemPrompt {
				t.Fatalf("check system prompt = %q", system)
			}
		}
		if !strings.Contains(brain.users[0], "hydrogen") || !strings.Contains(brain.users[0], "f1") || !strings.Contains(brain.users[0], "1766") {
			t.Fatalf("initial user prompt does not carry the element and facts: %q", brain.users[0])
		}

		data, err := os.ReadFile(e.Path("script.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got []Scene
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if len(got) != 8 || got[1].Narration != rewrite {
			t.Fatalf("rewritten script = %+v", got)
		}
		for i := range got {
			if i == 1 {
				continue
			}
			if !reflect.DeepEqual(got[i], original[i]) {
				t.Errorf("supported scene %d changed: got %+v, want %+v", i, got[i], original[i])
			}
		}
		if !hasScript(e) {
			t.Fatal("hasScript did not recognize script.json")
		}
		cleanScript(e)
		if _, err := os.Stat(e.Path("script.json")); !os.IsNotExist(err) {
			t.Fatalf("cleanScript left script.json: %v", err)
		}
	})
}
