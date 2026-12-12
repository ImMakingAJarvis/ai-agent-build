package models

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBuildVisionRequest(t *testing.T) {
	jpg := []byte("\xff\xd8fakejpeg")
	body, err := BuildVisionRequest("m", "be brief", "who is there?", jpg, 1)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Model     string `json:"model"`
		IDSlot    int    `json:"id_slot"`
		MaxTokens int    `json:"max_tokens"`
		Stream    bool   `json:"stream"`
		Messages  []struct {
			Role    string `json:"role"`
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				ImageURL struct {
					URL string `json:"url"`
				} `json:"image_url"`
			} `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Model != "m" || got.IDSlot != 1 || got.Stream || got.MaxTokens == 0 {
		t.Fatalf("bad envelope: %+v", got)
	}
	if len(got.Messages) != 2 || got.Messages[0].Role != "system" || got.Messages[1].Role != "user" {
		t.Fatalf("bad messages: %+v", got.Messages)
	}
	u := got.Messages[1].Content
	if len(u) != 2 || u[0].Type != "text" || u[0].Text != "who is there?" || u[1].Type != "image_url" {
		t.Fatalf("bad user parts: %+v", u)
	}
	const pre = "data:image/jpeg;base64,"
	if !strings.HasPrefix(u[1].ImageURL.URL, pre) {
		t.Fatalf("not a data URL: %.40s", u[1].ImageURL.URL)
	}
	dec, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(u[1].ImageURL.URL, pre))
	if string(dec) != string(jpg) {
		t.Fatal("image bytes did not round-trip")
	}
	if _, err := BuildVisionRequest("m", "", "q", nil, 0); err == nil {
		t.Fatal("empty image should fail")
	}
	b2, _ := BuildVisionRequest("m", "", "q", jpg, 0)
	if strings.Contains(string(b2), "id_slot") {
		t.Fatal("slot 0 must not be pinned")
	}
}

func TestChatImage(t *testing.T) {
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(b), "image_url") {
			t.Error("no image_url in body")
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"a red car"}}]}`))
	}))
	defer srv.Close()
	c := NewClientWithBase(srv.URL)
	c.authKey = "k"
	got, err := c.ChatImage("m", "", "what?", []byte("x"), 0)
	if err != nil || got != "a red car" || auth != "Bearer k" {
		t.Fatalf("got %q %v auth=%q", got, err, auth)
	}
}
