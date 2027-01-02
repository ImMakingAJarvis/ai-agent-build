package elements

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakeResearchBrain struct {
	claims []Fact
	calls  int
	system string
	user   string
}

func (f *fakeResearchBrain) AskJSON(_ context.Context, system, user string, out any) error {
	f.calls++
	f.system = system
	f.user = user
	claims, ok := out.(*[]Fact)
	if !ok {
		return fmt.Errorf("research test brain output has type %T", out)
	}
	*claims = append([]Fact(nil), f.claims...)
	return nil
}

func installResearchFakes(t *testing.T, hits map[string][]researchHit, pages map[string]string, brain researchBrain) {
	t.Helper()
	oldSearch, oldFetch, oldBrain := braveSearch, fetchPage, newResearchBrain
	t.Cleanup(func() {
		braveSearch = oldSearch
		fetchPage = oldFetch
		newResearchBrain = oldBrain
	})
	braveSearch = func(_ context.Context, query string) ([]researchHit, error) {
		results, ok := hits[query]
		if !ok {
			return nil, fmt.Errorf("no fake results for %q", query)
		}
		return results, nil
	}
	fetchPage = func(_ context.Context, rawURL string) (string, error) {
		text, ok := pages[rawURL]
		if !ok {
			return "", fmt.Errorf("no fake page for %s", rawURL)
		}
		return text, nil
	}
	newResearchBrain = func() researchBrain { return brain }
}

func researchTestEpisode(t *testing.T, slug string) *Episode {
	t.Helper()
	t.Setenv("ELEMENTS_DIR", t.TempDir())
	e, err := OpenEpisode(slug)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func researchTestSource(rawURL, quote string) FactSource {
	return FactSource{URL: rawURL, Title: "test source", Quote: quote}
}

func TestResearch(t *testing.T) {
	t.Run("default topics", func(t *testing.T) {
		want := []string{
			"Boyle's flammable gas from metal and acid",
			"Cavendish in 1766",
			"Lavoisier naming it water-former",
			"the hydrogen spectrum and the atom",
			"hydrogen in stars",
		}
		if got := defaultTopics("hydrogen"); !reflect.DeepEqual(got, want) {
			t.Fatalf("defaultTopics(hydrogen) = %#v, want %#v", got, want)
		}
		wantOther := []string{"history of oxygen", "discovery of oxygen", "oxygen in everyday life"}
		if got := defaultTopics("oxygen"); !reflect.DeepEqual(got, wantOther) {
			t.Fatalf("defaultTopics(oxygen) = %#v, want %#v", got, wantOther)
		}
	})

	const pageA = "Hydrogen is the lightest element and was discovered in 1766."
	const pageB = "Cavendish isolated hydrogen in 1766 using metal and acid."
	const urlA = "https://a.example/page"
	const urlB = "https://b.example/page"

	t.Run("same domain is dropped", func(t *testing.T) {
		claim := Fact{Claim: "Hydrogen was discovered", Sources: []FactSource{
			researchTestSource("https://www.a.example/page", "Hydrogen is the lightest element"),
			researchTestSource("https://a.example/other", "Cavendish isolated hydrogen in 1766"),
		}}
		pages := map[string]string{
			"https://www.a.example/page": pageA,
			"https://a.example/other":    pageB,
		}
		if got := acceptResearchClaims([]Fact{claim}, pages); len(got) != 0 {
			t.Fatalf("same-domain claim survived: %+v", got)
		}
	})

	t.Run("quote must occur in its page", func(t *testing.T) {
		claim := Fact{Claim: "Hydrogen was discovered", Sources: []FactSource{
			researchTestSource(urlA, "this quote is not present in the fetched page"),
			researchTestSource(urlB, "Cavendish isolated hydrogen in 1766"),
		}}
		pages := map[string]string{urlA: pageA, urlB: pageB}
		if got := acceptResearchClaims([]Fact{claim}, pages); len(got) != 0 {
			t.Fatalf("claim with an absent quote survived: %+v", got)
		}
	})

	t.Run("good claim survives and run writes facts", func(t *testing.T) {
		claims := make([]Fact, 8)
		for i := range claims {
			claims[i] = Fact{
				Claim: fmt.Sprintf("Hydrogen fact %d", i+1),
				Sources: []FactSource{
					researchTestSource(urlA, "  HYDROGEN   IS THE LIGHTEST ELEMENT "),
					researchTestSource(urlB, "cavendish isolated hydrogen in 1766"),
				},
			}
		}
		brain := &fakeResearchBrain{claims: claims}
		hits := map[string][]researchHit{
			"custom topic": {
				{Title: "A", URL: urlA, Description: "page A"},
				{Title: "B", URL: urlB, Description: "page B"},
			},
		}
		pages := map[string]string{urlA: pageA, urlB: pageB}
		installResearchFakes(t, hits, pages, brain)
		e := researchTestEpisode(t, "hydrogen")
		e.State.Topics = []string{"custom topic"}
		if err := runResearch(context.Background(), e); err != nil {
			t.Fatalf("runResearch: %v", err)
		}
		if brain.calls != 1 || !strings.Contains(brain.system, "careful researcher") ||
			!strings.Contains(brain.user, "custom topic") || !strings.Contains(brain.user, pageA) {
			t.Fatalf("fake brain calls=%d system=%q user=%q", brain.calls, brain.system, brain.user)
		}
		data, err := os.ReadFile(e.Path("facts.json"))
		if err != nil {
			t.Fatal(err)
		}
		var got []Fact
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if len(got) != 8 {
			t.Fatalf("facts.json contains %d facts, want 8", len(got))
		}
		for i, fact := range got {
			wantID := fmt.Sprintf("f%d", i+1)
			if fact.ID != wantID {
				t.Errorf("fact %d ID = %q, want %q", i, fact.ID, wantID)
			}
		}
		if !reflect.DeepEqual(e.State.Topics, []string{"custom topic"}) {
			t.Fatalf("state topics = %#v", e.State.Topics)
		}
		if !hasFacts(e) {
			t.Fatal("hasFacts did not recognize eight facts")
		}
		cleanFacts(e)
		if _, err := os.Stat(e.Path("facts.json")); !os.IsNotExist(err) {
			t.Fatalf("cleanFacts left facts.json: %v", err)
		}
	})

	t.Run("too few surviving claims", func(t *testing.T) {
		brain := &fakeResearchBrain{claims: []Fact{{
			Claim: "Hydrogen was discovered",
			Sources: []FactSource{
				researchTestSource(urlA, "Hydrogen is the lightest element"),
				researchTestSource(urlB, "Cavendish isolated hydrogen in 1766"),
			},
		}}}
		hits := map[string][]researchHit{"custom topic": {
			{Title: "A", URL: urlA},
			{Title: "B", URL: urlB},
		}}
		pages := map[string]string{urlA: pageA, urlB: pageB}
		installResearchFakes(t, hits, pages, brain)
		e := researchTestEpisode(t, "hydrogen")
		e.State.Topics = []string{"custom topic"}
		err := runResearch(context.Background(), e)
		if err == nil || !strings.Contains(err.Error(), "only 1 claim(s) survived, need 8") {
			t.Fatalf("runResearch error = %v", err)
		}
	})

	t.Run("fetch failure drops only that source", func(t *testing.T) {
		claims := make([]Fact, 8)
		for i := range claims {
			claims[i] = Fact{Claim: fmt.Sprintf("Hydrogen fact %d", i+1), Sources: []FactSource{
				researchTestSource(urlA, "Hydrogen is the lightest element"),
				researchTestSource(urlB, "Cavendish isolated hydrogen in 1766"),
			}}
		}
		brain := &fakeResearchBrain{claims: claims}
		hits := map[string][]researchHit{"custom topic": {
			{Title: "missing", URL: "https://missing.example/page"},
			{Title: "A", URL: urlA},
			{Title: "B", URL: urlB},
		}}
		pages := map[string]string{urlA: pageA, urlB: pageB}
		installResearchFakes(t, hits, pages, brain)
		e := researchTestEpisode(t, "hydrogen")
		e.State.Topics = []string{"custom topic"}
		if err := runResearch(context.Background(), e); err != nil {
			t.Fatalf("runResearch failed after one page fetch failed: %v", err)
		}
	})

	t.Run("HTTP requests", func(t *testing.T) {
		t.Setenv("BRAVE_API_KEY", "test-brave-key")
		oldURL := braveSearchURL
		t.Cleanup(func() { braveSearchURL = oldURL })
		if got := httpClient().Timeout; got != 30*time.Second {
			t.Fatalf("httpClient timeout = %v, want 30s", got)
		}

		brave := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Query().Get("q") != "hydrogen" || r.URL.Query().Get("count") != "8" {
				t.Errorf("Brave request = %s %s", r.Method, r.URL.String())
			}
			if got := r.Header.Get("User-Agent"); got != userAgent {
				t.Errorf("Brave User-Agent = %q", got)
			}
			if got := r.Header.Get("Accept"); got != "application/json" {
				t.Errorf("Brave Accept = %q", got)
			}
			if got := r.Header.Get("X-Subscription-Token"); got != "test-brave-key" {
				t.Errorf("Brave token header = %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"web": map[string]any{"results": []map[string]string{
				{"title": "one", "url": "https://one.example", "description": "first"},
				{"title": "two", "url": "https://two.example", "description": "second"},
			}}})
		}))
		defer brave.Close()
		braveSearchURL = brave.URL + "/res/v1/web/search"
		hits, err := braveSearchHTTP(context.Background(), "hydrogen")
		if err != nil {
			t.Fatalf("braveSearchHTTP: %v", err)
		}
		if len(hits) != 2 || hits[0].Title != "one" || hits[0].URL != "https://one.example" {
			t.Fatalf("Brave hits = %+v", hits)
		}

		page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if got := r.Header.Get("User-Agent"); got != userAgent {
				t.Errorf("page User-Agent = %q", got)
			}
			for _, header := range []string{"Authorization", "Cookie", "From", "Referer", "X-Forwarded-For", "X-Requested-With", "X-Subscription-Token"} {
				if r.Header.Get(header) != "" {
					t.Errorf("page sent identifying header %s", header)
				}
			}
			_, _ = w.Write([]byte(`<html><style>hidden style</style><script>hidden script</script><body><h1> Hydrogen   is </h1><p>the lightest element &amp; more</p></body></html>`))
		}))
		defer page.Close()
		text, err := fetchPageHTTP(context.Background(), page.URL)
		if err != nil {
			t.Fatalf("fetchPageHTTP: %v", err)
		}
		if text != "Hydrogen is the lightest element & more" {
			t.Fatalf("fetched plain text = %q", text)
		}
	})
}
