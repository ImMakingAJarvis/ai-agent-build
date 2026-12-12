// approver.go is the Discord approver (card ELR-115, M4.4e): it
// follows loopd's event stream (GET /v1/events) and, when a call parks
// for the owner's approval (approval.requested) or its one reminder is
// due (approval.reminder), asks the owner on Discord with Approve and
// Deny buttons. A press by the owner is POSTed to
// /v1/tasks/{job}/approvals with the approval's stored hash and
// decided_by discord:<id>; a press by anyone else is ignored. The
// request text is the stream's data — the API has already passed it
// through the redactor (card ELR-96), the same redact path as every
// other endpoint — so the approver never fetches raw text elsewhere.
package approver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// Buttons is what the approver asks with: the two choices the owner has
// on a parked call.
var Buttons = []string{"Approve", "Deny"}

// Sender asks the owner a buttoned question and reports the choice that
// was pressed with the Discord id of the user who pressed it. The real
// Sender is the Discord button path cmd/jarvis-discord uses
// (internal/chat.Discord.Ask): its interaction handler resolves only
// the owner's press, so by is the owner's id — the by check in
// askAndDecide is the belt to that suspenders.
type Sender interface {
	Ask(ctx context.Context, text string, buttons []string) (choice string, by string, err error)
}

// Approver asks the owner about parked approvals (card ELR-115). Run is
// meant to be one goroutine in loopd, started when discord.approver is
// on (card ELR-115, M4.4e).
type Approver struct {
	// LoopdURL is the base URL of the loopd API to follow and decide
	// on, e.g. http://127.0.0.1:9110.
	LoopdURL string
	// Token is the loopd API bearer token.
	Token string
	// OwnerID is the owner's Discord user id: a press by anyone else is
	// ignored, and the decision is recorded as decided_by
	// discord:<OwnerID>.
	OwnerID string
	// Send is the buttoned question path to the owner.
	Send Sender
	// LinkBase is the base of the links the Discord message carries:
	// the box's LAN address (e.g. http://111.1.2.27:9110), never
	// localhost — the message lands on the owner's phone, not on the
	// box. Empty: the message carries no link.
	LinkBase string
}

// approvalData is the data the loop puts on approval.requested and
// approval.reminder (runtime/loop, card ELR-115): the job, the
// approval id, the hash that binds the decision to the exact call it
// covers, and the one-line request summary.
type approvalData struct {
	Job        string `json:"job"`
	ApprovalID string `json:"approval_id"`
	Hash       string `json:"hash"`
	Summary    string `json:"summary"`
}

// Run follows GET /v1/events until ctx ends. On approval.requested and
// approval.reminder it asks the owner (Send.Ask with the Approve and
// Deny buttons) and, on the owner's press, decides the approval
// through POST /v1/tasks/{job}/approvals. If the stream drops (the
// daemon restarted) it re-follows after a short pause, so a restart
// does not strand the approver.
func (a *Approver) Run(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := a.follow(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			return nil // the stream ended cleanly (the broker closed)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// follow reads one GET /v1/events stream to its end.
func (a *Approver) follow(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base()+"/v1/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.Token)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("approver: GET /v1/events: %s", resp.Status)
	}
	var (
		evType string
		data   *approvalData
	)
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			evType = strings.TrimSpace(line[len("event:"):])
		case strings.HasPrefix(line, "data:"):
			d := new(approvalData)
			if err := json.Unmarshal([]byte(strings.TrimSpace(line[len("data:"):])), d); err != nil {
				data = nil // not JSON, or not ours: skip the frame
				break
			}
			if d.Job == "" {
				data = nil // an event of another kind
				break
			}
			data = d
		case line == "":
			if data != nil && (evType == "approval.requested" || evType == "approval.reminder") {
				if err := a.askAndDecide(ctx, *data); err != nil && ctx.Err() == nil {
					// One failed ask or decide does not kill the
					// stream: the next event still matters.
					log.Printf("approver: %v", err)
				}
			}
			evType, data = "", nil
		}
	}
	return sc.Err()
}

// askAndDecide sends one approval ask to the owner and acts on the
// press: the owner's Approve or Deny is POSTed with the stored hash and
// decided_by discord:<OwnerID>; a press by anyone else (by != OwnerID)
// is ignored, and so is a choice that is neither of the two.
func (a *Approver) askAndDecide(ctx context.Context, d approvalData) error {
	text := d.Summary
	if base := strings.TrimSuffix(a.LinkBase, "/"); base != "" {
		text += "\n" + base + "/v1/tasks/" + d.Job
	}
	choice, by, err := a.Send.Ask(ctx, text, Buttons)
	if err != nil {
		return err
	}
	if by != a.OwnerID {
		return nil // a press from anyone else is ignored
	}
	decision, note := "", ""
	switch choice {
	case "Approve":
		decision = "approve"
	case "Deny":
		decision = "deny"
		note = "denied via discord"
	default:
		return nil // an unrecognised press changes nothing
	}
	return a.decide(ctx, d, decision, note)
}

// decide POSTs the decision to /v1/tasks/{job}/approvals with the
// approval's stored hash — the hash DecideApproval checks the decision
// against (card ELR-109).
func (a *Approver) decide(ctx context.Context, d approvalData, decision, note string) error {
	body, err := json.Marshal(map[string]string{
		"approval_id": d.ApprovalID,
		"hash":        d.Hash,
		"decision":    decision,
		"note":        note,
		"decided_by":  "discord:" + a.OwnerID,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		a.base()+"/v1/tasks/"+d.Job+"/approvals", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("approver: POST /v1/tasks/%s/approvals: %s", d.Job, resp.Status)
	}
	return nil
}

// base is LoopdURL without a trailing slash.
func (a *Approver) base() string {
	return strings.TrimSuffix(a.LoopdURL, "/")
}
