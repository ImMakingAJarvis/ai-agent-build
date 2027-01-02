package elements

import (
	"strings"
	"testing"
)

func TestStyle(t *testing.T) {
	const want = "Cute storybook illustration, soft rounded shapes, thick clean outlines, gentle pastel colours, warm light, simple uncluttered background. All people are small rounded figures with smooth lavender skin, a round head, two black dot eyes and a small smile, with no nose and no other facial features. No text, no letters, no watermark."

	if got := StylePrefix(); got != want {
		t.Errorf("StylePrefix() = %q, want exact art style", got)
	}
	if got := StylePrompt("a flask on a bench"); got != want+"\n"+"a flask on a bench" {
		t.Errorf("StylePrompt() = %q, want prefix, newline, and prompt", got)
	}
	if err := CheckPrompt("a man with brown skin and a beard"); err == nil {
		t.Error("CheckPrompt accepted brown skin and a beard")
	}
	if err := CheckPrompt("a figure in a plum wig holding a glass flask"); err != nil {
		t.Errorf("CheckPrompt rejected plum hair: %v", err)
	}

	for _, prompt := range []string{
		"A MAN WITH BROWN SKIN",
		"a figure with white skin",
		"a figure with grey skin",
		"a figure with a nose",
		"a figure with tattoos",
	} {
		if err := CheckPrompt(prompt); err == nil {
			t.Errorf("CheckPrompt(%q) unexpectedly succeeded", prompt)
		}
	}
	for _, prompt := range []string{
		"a figure with white hair",
		"a figure with grey hair",
		"a racing figure",
	} {
		if err := CheckPrompt(prompt); err != nil {
			t.Errorf("CheckPrompt(%q) unexpectedly failed: %v", prompt, err)
		}
	}

	valid := ImageReport{SkinLavender: true, FacesSimple: true}
	if err := CheckImageReport(valid); err != nil {
		t.Errorf("CheckImageReport rejected a valid report: %v", err)
	}
	for _, tc := range []struct {
		name string
		rep  ImageReport
		want string
	}{
		{name: "skin", rep: ImageReport{FacesSimple: true}, want: "lavender"},
		{name: "face", rep: ImageReport{SkinLavender: true}, want: "face"},
		{name: "text", rep: ImageReport{SkinLavender: true, FacesSimple: true, TextPresent: true}, want: "text"},
		{name: "missing object", rep: ImageReport{SkinLavender: true, FacesSimple: true, MissingObjects: []string{"glass flask"}}, want: "glass flask"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckImageReport(tc.rep)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("CheckImageReport() error = %v, want text %q", err, tc.want)
			}
		})
	}
}
