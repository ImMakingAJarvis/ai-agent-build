package dashboard

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/mockups"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

func TestMockupNamesStayHiddenUntilThePick(t *testing.T) {
	s := newTestServer(t)
	dir := filepath.Join(planData(t, ""), "mockups")
	if rec := planPost(t, s, "/api/mockups", `{"brief":"x"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("short brief: %d", rec.Code)
	}
	if rec := planPost(t, s, "/api/mockups", `{"brief":"A status page for the washing machine"}`); rec.Code != http.StatusOK {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	c := mockups.List(dir)[0]
	get := func() string {
		return planDo(t, s, http.MethodGet, "/api/mockups", "", "", nil).Body.String()
	}
	blind := func(when string) {
		t.Helper()
		for _, leak := range append(c.Models[:], "seconds", "DeepSeek", "Mistral") {
			if strings.Contains(get(), leak) {
				t.Fatalf("%s: the list gives away %q: %s", when, leak, get())
			}
		}
	}
	for i := range c.Models {
		blind("before side finished")
		if err := mockups.Save(dir, c.ID, i, "<html>x</html>", mockups.Result{Seconds: 700, Finished: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	blind("before the pick")

	page := planDo(t, s, http.MethodGet, "/mockups/"+c.ID+"/a", "", "", nil)
	if page.Code != http.StatusOK || !strings.HasPrefix(page.Header().Get("Content-Security-Policy"), "sandbox;") {
		t.Fatalf("page: %d %v", page.Code, page.Header())
	}
	if rec := planPost(t, s, "/api/mockups/"+c.ID+"/pick", `{"side":"b"}`); rec.Code != http.StatusOK {
		t.Fatalf("pick: %d %s", rec.Code, rec.Body)
	}
	if out := get(); !strings.Contains(out, `"pick":"b"`) || !strings.Contains(out, `"seconds":700`) || !strings.Contains(strings.ToLower(out), "mistral") {
		t.Fatalf("names and times are not shown after the pick: %s", out)
	}
}

func TestMockupsAreOwnerOnly(t *testing.T) {
	s := newTestServer(t)
	planData(t, "")
	guest := &users.User{ID: "mia", Role: "human"}
	if rec := planDo(t, s, http.MethodPost, "/api/mockups", "application/json", `{"brief":"A status page for the washer"}`, guest); rec.Code != http.StatusForbidden {
		t.Fatalf("guest: %d", rec.Code)
	}
	if rec := planDo(t, s, http.MethodPost, "/api/mockups", "text/plain", `{"brief":"A status page for the washer"}`, nil); rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("form post: %d", rec.Code)
	}
}
