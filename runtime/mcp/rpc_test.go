package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToolsCallRoundTrip(t *testing.T) {
	args := json.RawMessage(`{"msg":"hi","n":3}`)
	params, err := json.Marshal(CallParams{Name: "echo", Arguments: args})
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	body, err := Encode(Request{
		JSONRPC: "2.0",
		ID:      json.RawMessage(`"req-1"`),
		Method:  "tools/call",
		Params:  params,
	})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if body[len(body)-1] != '\n' {
		t.Fatalf("Encode: missing trailing newline: %q", body)
	}

	r, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if r.JSONRPC != "2.0" {
		t.Errorf("jsonrpc = %q", r.JSONRPC)
	}
	if string(r.ID) != `"req-1"` {
		t.Errorf("id = %s", r.ID)
	}
	if r.Method != "tools/call" {
		t.Errorf("method = %q", r.Method)
	}
	var got CallParams
	if err := json.Unmarshal(r.Params, &got); err != nil {
		t.Fatalf("params: %v", err)
	}
	if got.Name != "echo" || string(got.Arguments) != `{"msg":"hi","n":3}` {
		t.Errorf("call params = %+v", got)
	}

	// Numeric IDs survive too.
	nb, err := Encode(Request{JSONRPC: "2.0", ID: json.RawMessage(`42`), Method: "ping"})
	if err != nil {
		t.Fatalf("Encode numeric: %v", err)
	}
	r2, err := DecodeRequest(nb)
	if err != nil {
		t.Fatalf("DecodeRequest numeric: %v", err)
	}
	if string(r2.ID) != "42" || r2.IsNotification() {
		t.Errorf("numeric id: %s notification=%v", r2.ID, r2.IsNotification())
	}
}

func TestNotificationWithoutID(t *testing.T) {
	body := []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	r, err := DecodeRequest(body)
	if err != nil {
		t.Fatalf("DecodeRequest: %v", err)
	}
	if !r.IsNotification() {
		t.Error("absent id should be a notification")
	}
	r, err = DecodeRequest([]byte(`{"jsonrpc":"2.0","id":null,"method":"m"}`))
	if err != nil {
		t.Fatalf("DecodeRequest null id: %v", err)
	}
	if !r.IsNotification() {
		t.Error("null id should be a notification")
	}
}

func TestReplyErrorKeepsIDAndCode(t *testing.T) {
	r := Request{JSONRPC: "2.0", ID: json.RawMessage(`"abc"`), Method: "tools/call"}
	resp, err := r.ReplyError(Error{Code: MethodNotFound, Message: "unknown tool"})
	if err != nil {
		t.Fatalf("ReplyError: %v", err)
	}
	if string(resp.ID) != `"abc"` {
		t.Errorf("id = %s", resp.ID)
	}
	if resp.Error == nil || resp.Error.Code != MethodNotFound {
		t.Errorf("error = %+v", resp.Error)
	}
	if resp.Result != nil {
		t.Errorf("result should be empty, got %s", resp.Result)
	}
	out, err := Encode(resp)
	if err != nil {
		t.Fatalf("Encode response: %v", err)
	}
	if !strings.Contains(string(out), `"code":-32601`) {
		t.Errorf("encoded response missing code: %s", out)
	}

	ok, err := r.Reply(CallResult{Content: []Content{{Type: "text", Text: "done"}}})
	if err != nil {
		t.Fatalf("Reply: %v", err)
	}
	if string(ok.ID) != `"abc"` || ok.Error != nil {
		t.Errorf("success reply = %+v", ok)
	}
	var back CallResult
	if err := json.Unmarshal(ok.Result, &back); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if len(back.Content) != 1 || back.Content[0].Text != "done" || back.IsError {
		t.Errorf("result = %+v", back)
	}
}

func TestDecodeRequestRejectsNonObject(t *testing.T) {
	for _, body := range []string{`[1,2]`, `"str"`, `42`, `not json`} {
		if _, err := DecodeRequest([]byte(body)); err == nil {
			t.Errorf("body %q should fail to decode", body)
		}
	}
}