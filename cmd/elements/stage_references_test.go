package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func referenceTestEpisode(t *testing.T, scenes map[string]referenceStoryboardScene) *Episode {
	t.Helper()
	t.Setenv("ELEMENTS_DIR", t.TempDir())
	e, err := OpenEpisode("hydrogen")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(scenes)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Path("storyboard.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

func referenceTestScenes() map[string]referenceStoryboardScene {
	scenes := make(map[string]referenceStoryboardScene, 8)
	for i := 1; i <= 8; i++ {
		scenes[fmt.Sprintf("%02d", i)] = referenceStoryboardScene{
			People:  []string{},
			Objects: []string{},
		}
	}
	scene := scenes["01"]
	scene.People = []string{"Ada Lovelace"}
	scene.Objects = []string{"glass flask"}
	scenes["01"] = scene
	scene = scenes["02"]
	scene.Objects = []string{"mystery device"}
	scenes["02"] = scene
	return scenes
}

func referenceMetadata(licence, artist, date string) map[string]any {
	return map[string]any{
		"LicenseShortName": map[string]string{"value": licence},
		"Artist":           map[string]string{"value": artist},
		"DateTimeOriginal": map[string]string{"value": date},
	}
}

func referenceImage(url, thumburl, page, licence, artist, date string) map[string]any {
	return map[string]any{
		"url":            url,
		"thumburl":       thumburl,
		"descriptionurl": page,
		"extmetadata":    referenceMetadata(licence, artist, date),
	}
}

func TestReferences(t *testing.T) {
	t.Run("licence filter downloads and records credits", func(t *testing.T) {
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/w/api.php" {
				if got := r.Header.Get("User-Agent"); got != userAgent {
					t.Errorf("Commons User-Agent = %q, want %q", got, userAgent)
				}
				query := r.URL.Query()
				for key, want := range map[string]string{
					"action": "query", "format": "json", "generator": "search",
					"gsrnamespace": "6", "gsrlimit": "10", "prop": "imageinfo",
					"iiprop": "url|extmetadata", "iiurlwidth": "1024",
				} {
					if got := query.Get(key); got != want {
						t.Errorf("Commons query %s = %q, want %q", key, got, want)
					}
				}
				name := query.Get("gsrsearch")
				if name == "" {
					t.Error("Commons query has no gsrsearch")
				}
				pages := map[string]any{}
				switch name {
				case "Ada Lovelace":
					pages = map[string]any{
						"1": map[string]any{
							"title":     "File:Rejected.jpg",
							"imageinfo": []any{referenceImage(server.URL+"/rejected.jpg", "", server.URL+"/rejected-page", "CC BY-SA 4.0", "Rejected", "1900")},
						},
						"2": map[string]any{
							"title":     "File:Ada Lovelace.jpg",
							"imageinfo": []any{referenceImage(server.URL+"/ada-full.jpg", server.URL+"/ada-thumb.jpg", "https://commons.wikimedia.org/wiki/File:Ada_Lovelace.jpg", "Public domain", "<b>Ada</b> &amp; Co", "<span>1766</span>")},
						},
					}
				case "glass flask":
					pages = map[string]any{
						"1": map[string]any{
							"title":     "File:Glass flask.jpg",
							"imageinfo": []any{referenceImage(server.URL+"/flask.jpg", "", "https://commons.wikimedia.org/wiki/File:Glass_flask.jpg", "CC0", "", "2020")},
						},
					}
				case "mystery device":
					pages = map[string]any{
						"1": map[string]any{
							"title":     "File:Mystery.jpg",
							"imageinfo": []any{referenceImage(server.URL+"/mystery.jpg", "", server.URL+"/mystery-page", "CC BY-SA 4.0", "Nobody", "2020")},
						},
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"pages": pages}})
				return
			}
			if got := r.Header.Get("User-Agent"); got != userAgent {
				t.Errorf("download User-Agent = %q, want %q", got, userAgent)
			}
			_, _ = w.Write([]byte("fake image: " + r.URL.Path))
		}))
		defer server.Close()
		oldURL := commonsAPIURL
		t.Cleanup(func() { commonsAPIURL = oldURL })
		commonsAPIURL = server.URL + "/w/api.php"

		e := referenceTestEpisode(t, referenceTestScenes())
		if err := runReferences(context.Background(), e); err != nil {
			t.Fatalf("runReferences: %v", err)
		}

		for key, want := range map[string]string{
			"ada-lovelace": "fake image: /ada-thumb.jpg",
			"glass-flask":  "fake image: /flask.jpg",
		} {
			data, err := os.ReadFile(e.Path("refs", key+".jpg"))
			if err != nil {
				t.Fatalf("read %s: %v", key, err)
			}
			if got := string(data); got != want {
				t.Errorf("%s contents = %q, want %q", key, got, want)
			}
		}
		if _, err := os.Stat(e.Path("refs", "mystery-device.jpg")); !os.IsNotExist(err) {
			t.Fatalf("rejected licence left an image: %v", err)
		}

		data, err := os.ReadFile(e.Path("credits.json"))
		if err != nil {
			t.Fatal(err)
		}
		var credits []Credit
		if err := json.Unmarshal(data, &credits); err != nil {
			t.Fatal(err)
		}
		if len(credits) != 2 {
			t.Fatalf("credits.json contains %d credits, want 2: %+v", len(credits), credits)
		}
		ada := credits[0]
		if ada.Key != "ada-lovelace" || ada.Title != "File:Ada Lovelace.jpg" ||
			ada.FilePage != "https://commons.wikimedia.org/wiki/File:Ada_Lovelace.jpg" ||
			ada.Author != "Ada & Co" || ada.Licence != "Public domain" ||
			ada.Date != "1766" || ada.File != filepath.Join("refs", "ada-lovelace.jpg") {
			t.Errorf("Ada credit = %+v", ada)
		}
		flask := credits[1]
		if flask.Key != "glass-flask" || flask.Author != "" || flask.Licence != "CC0" ||
			flask.File != filepath.Join("refs", "glass-flask.jpg") {
			t.Errorf("flask credit = %+v", flask)
		}
		if !hasReferences(e) {
			t.Fatal("hasReferences did not recognize credits.json")
		}
		cleanReferences(e)
		if _, err := os.Stat(e.Path("credits.json")); !os.IsNotExist(err) {
			t.Fatalf("cleanReferences left credits.json: %v", err)
		}
		if _, err := os.Stat(e.Path("refs")); !os.IsNotExist(err) {
			t.Fatalf("cleanReferences left refs/: %v", err)
		}
	})

	t.Run("no acceptable file writes an empty array", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"query": map[string]any{"pages": map[string]any{}}})
		}))
		defer server.Close()
		oldURL := commonsAPIURL
		t.Cleanup(func() { commonsAPIURL = oldURL })
		commonsAPIURL = server.URL + "/w/api.php"

		scenes := map[string]referenceStoryboardScene{
			"01": {People: []string{"nobody"}, Objects: []string{}},
		}
		e := referenceTestEpisode(t, scenes)
		if err := runReferences(context.Background(), e); err != nil {
			t.Fatalf("runReferences with no acceptable file: %v", err)
		}
		data, err := os.ReadFile(e.Path("credits.json"))
		if err != nil {
			t.Fatal(err)
		}
		var credits []Credit
		if err := json.Unmarshal(data, &credits); err != nil {
			t.Fatal(err)
		}
		if len(credits) != 0 || credits == nil {
			t.Fatalf("credits.json = %#v, want an empty array", credits)
		}
		if !hasReferences(e) {
			t.Fatal("hasReferences rejected an empty credits array")
		}
	})

	t.Run("metadata is stripped and bounded", func(t *testing.T) {
		long := strings.Repeat("x", 150)
		if got := referenceMetadataText("<b>"+long+"</b>", 120); len(got) != 120 {
			t.Fatalf("author length = %d, want 120", len(got))
		}
		if got := referenceMetadataText("<span>1766</span>", 40); got != "1766" {
			t.Fatalf("date = %q, want 1766", got)
		}
		if got := referenceSlug("  Ada Lovelace!  "); got != "ada-lovelace" {
			t.Fatalf("slug = %q, want ada-lovelace", got)
		}
		if got := referenceSlug(strings.Repeat("a", 50)); len(got) != 40 {
			t.Fatalf("slug length = %d, want 40", len(got))
		}
	})
}
