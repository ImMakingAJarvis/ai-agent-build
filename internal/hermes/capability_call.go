// CallCapability — the synchronous twin of runSubmitCapability (EVB-32)
// and the in-process equivalent of `jarvis-mq call` (plan §3.8, EVB-38):
// publish a capability request with reply-to on RabbitMQ's direct-reply
// pseudo-queue and wait for the Result in-process, instead of parking the
// answer on flow.hermes for the Discord watcher. jarvis-chat uses it to
// analyze a DM's image attachment inside the chat turn (the owner waits
// for one answer, not two messages), which the async submit+watch flow
// cannot do.
//
// The wire contract is the one cmd/jarvis-mq's runCall verified against
// the broker: the reply consumer is created BEFORE the publish, and the
// publish goes ON the consuming channel, so the broker rewrites the
// delivered request's reply-to property to a private per-caller queue and
// the capworker SDK answers that property (not the JSON body). autoAck is
// mandatory — the broker 406s a reply consumer that acknowledges.
//
// No catalog refusal gate here (unlike jarvis-mq call, which gates
// arbitrary user-named capabilities): the only caller today pins the
// capability to image.describe, a "runs alongside" placement (spare VRAM
// or CPU) that can never deadlock on the swap window.
package hermes

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
)

// CallCapability submits a capability request and waits up to timeout for
// its Result. refs are the input file/dir paths the worker reads; input
// carries any other k=v arguments. The request stays on the cap queue even
// when the call times out (the worker still processes it — at-most-once,
// its Result is dropped with the private reply queue), so a timeout is a
// caller-side give-up, not a cancellation.
func CallCapability(conn *queue.Conn, capability string, refs []string, input map[string]any, timeout time.Duration) (queue.Result, error) {
	if timeout <= 0 {
		return queue.Result{}, fmt.Errorf("hermes: CallCapability needs a positive timeout")
	}
	if !queue.ValidCapabilityName(capability) {
		return queue.Result{}, fmt.Errorf("hermes: CallCapability: %q is not a valid capability name", capability)
	}
	corr := "chat-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	deadline := time.Now().Add(timeout + time.Minute)
	m := queue.Message{
		ID:            "hermes-call-" + corr,
		Type:          "capability",
		Source:        "hermes",
		CreatedAt:     time.Now().UTC(),
		SchemaVersion: 2,
		Capability:    capability,
		CorrelationID: corr,
		ReplyTo:       queue.ReplyToDirect,
		Input:         input,
		InputRefs:     refs,
		Deadline:      &deadline,
	}
	qname := queue.CapQueueName(capability)
	if err := conn.EnsureCapQueue(qname); err != nil {
		return queue.Result{}, fmt.Errorf("hermes: CallCapability: ensure %s: %w", qname, err)
	}

	// Consume BEFORE publishing, on the channel the publish uses (file
	// header): a fast worker must not be able to answer before the
	// consumer exists, and the broker only rewrites reply-to for the
	// channel consuming amq.rabbitmq.reply-to.
	ch, err := conn.NewChannel()
	if err != nil {
		return queue.Result{}, fmt.Errorf("hermes: CallCapability: channel: %w", err)
	}
	defer ch.Close()
	replies, err := ch.Consume(queue.ReplyToDirect, "jarvis-chat-"+corr, true, false, false, false, nil)
	if err != nil {
		return queue.Result{}, fmt.Errorf("hermes: CallCapability: consume the direct reply queue: %w", err)
	}
	if err := conn.PublishOn(ch, m, qname+".default"); err != nil {
		return queue.Result{}, fmt.Errorf("hermes: CallCapability: publish: %w", err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case del, ok := <-replies:
			if !ok {
				return queue.Result{}, fmt.Errorf("hermes: CallCapability: reply consumer closed")
			}
			if !callResultMatches(del.CorrelationId, del.Body, corr) {
				continue // defensive: the private queue is per-caller
			}
			res, rerr := queue.DecodeResult(del.Body)
			if rerr != nil {
				return queue.Result{}, fmt.Errorf("hermes: CallCapability: the reply for corr %s is not a Result: %w", corr, rerr)
			}
			return res, nil
		case <-timer.C:
			return queue.Result{}, fmt.Errorf("hermes: CallCapability: timed out after %s waiting for the %s Result (corr=%s); the request is still on %s and the worker may still process it",
				timeout, capability, corr, qname)
		}
	}
}

// callResultMatches reports whether a delivery on the direct reply queue
// is the Result for corr: the AMQP correlation id first (the SDK mirrors
// it at publish), then the envelope field.
func callResultMatches(delCorrelationID string, body []byte, corr string) bool {
	if delCorrelationID != "" {
		return delCorrelationID == corr
	}
	res, err := queue.DecodeResult(body)
	return err == nil && res.CorrelationID == corr
}

// CaptionFromResult renders an image.describe Result as one caption
// paragraph for injection into chat context: the per-image captions from
// the index.json artifact (the worker's Summary is only a count), joined
// and length-capped. Any other capability (or an unreadable index) falls
// back to the Summary, then to a placeholder — callers always get
// something to put in front of the model.
func CaptionFromResult(r queue.Result) string {
	for _, a := range r.Artifacts {
		caption := indexCaption(a)
		if caption != "" {
			return caption
		}
	}
	if s := strings.TrimSpace(r.Summary); s != "" {
		return s
	}
	return "(the worker returned no description)"
}

// indexCaption reads one image.describe index.json artifact and renders
// its image captions as a single paragraph ("" when the file is not an
// index or cannot be read — the caller falls back).
func indexCaption(path string) string {
	idx := readDescribeIndex(path)
	if idx == nil {
		return ""
	}
	var sb strings.Builder
	for i, img := range idx.Images {
		if i >= 3 {
			fmt.Fprintf(&sb, "(and %d more image%s)", len(idx.Images)-3, plural(len(idx.Images)-3))
			break
		}
		caption := strings.Join(strings.Fields(img.Caption), " ")
		if caption == "" {
			continue
		}
		if len(caption) > 700 {
			caption = caption[:697] + "..."
		}
		if sb.Len() > 0 {
			sb.WriteString(" ")
		}
		sb.WriteString(caption)
	}
	return strings.TrimSpace(sb.String())
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// describeIndex is the image.describe index.json artifact's shape (the
// worker writes one per request; see cmd/image-describe-worker).
type describeIndex struct {
	Capability string `json:"capability"`
	Images     []struct {
		File    string   `json:"file"`
		Caption string   `json:"caption"`
		Tags    []string `json:"tags"`
	} `json:"images"`
}

// readDescribeIndex reads and validates one index.json artifact; "" →
// nil when the file is missing, unreadable, or not an image.describe
// index (the caller falls back to the Result's Summary).
func readDescribeIndex(path string) *describeIndex {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var idx describeIndex
	if err := json.Unmarshal(b, &idx); err != nil || idx.Capability != "image.describe" {
		return nil
	}
	return &idx
}