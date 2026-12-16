package queue

import (
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// TestBrokerConsumerTimeoutCoversACard: a task card holds its delivery
// unacked for all three 45-minute attempts. Under the broker's default
// 30 minutes the channel was closed and the card ran again (2026-12-16).
func TestBrokerConsumerTimeoutCoversACard(t *testing.T) {
	conf, err := os.ReadFile("../../rabbitmq/rabbitmq.conf")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^consumer_timeout\s*=\s*(\d+)\s*$`).FindSubmatch(conf)
	if m == nil {
		t.Fatal("rabbitmq.conf sets no consumer_timeout; the broker default is 30 minutes")
	}
	ms, _ := strconv.Atoi(string(m[1]))
	if got, want := time.Duration(ms)*time.Millisecond, 3*45*time.Minute; got <= want {
		t.Errorf("consumer_timeout = %s, want more than %s", got, want)
	}
}
