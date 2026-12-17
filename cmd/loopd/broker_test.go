// broker_test.go — the startup broker wait (the 2026-12-17 incident:
// loopd started during a stack restart, its one-shot dial failed, and it
// ran broker-less for hours with the capability tool off). dialBroker
// must retry until its deadline, give up with the last error, and
// LOOPD_BROKER_WAIT must parse to a duration with a sane default.
package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

// deadBrokerURL points at a port nothing listens on, so every dial fails
// fast with connection refused.
const deadBrokerURL = "amqp://guest:guest@127.0.0.1:1"

func TestDialBrokerGivesUpAtDeadline(t *testing.T) {
	t.Setenv("RABBITMQ_URL", deadBrokerURL)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	conn, err := dialBroker(ctx, 300*time.Millisecond)
	if err == nil {
		conn.Close()
		t.Fatal("dialBroker succeeded against a dead broker")
	}
	if !strings.Contains(err.Error(), "no broker after") {
		t.Errorf("error %q does not say the wait expired", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("dialBroker took %v to give up; the deadline is 300ms", elapsed)
	}
}

func TestDialBrokerZeroWaitIsSingleAttempt(t *testing.T) {
	t.Setenv("RABBITMQ_URL", deadBrokerURL)
	start := time.Now()
	if _, err := dialBroker(context.Background(), 0); err == nil {
		t.Fatal("dialBroker succeeded against a dead broker")
	}
	// A single attempt must not wait out the retry cadence.
	if elapsed := time.Since(start); elapsed > brokerRetryInterval {
		t.Errorf("wait<=0 took %v; expected a single immediate attempt", elapsed)
	}
}

func TestDialBrokerNoURLFailsFast(t *testing.T) {
	// No broker URL configured is not a race: the wait must not hold
	// startup (newDeps runs in tests with no broker at all).
	t.Setenv("RABBITMQ_URL", "")
	t.Setenv("JARVIS_SETTINGS_FILE", "")
	t.Setenv("JARVIS_DATA_DIR", t.TempDir())
	start := time.Now()
	if _, err := dialBroker(context.Background(), time.Hour); err == nil {
		t.Fatal("dialBroker succeeded with no broker configured")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("no-URL dial took %v; it must fail on the first attempt", elapsed)
	}
}

func TestDialBrokerStopsOnContext(t *testing.T) {
	t.Setenv("RABBITMQ_URL", deadBrokerURL)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	if _, err := dialBroker(ctx, time.Hour); err == nil {
		t.Fatal("dialBroker succeeded against a dead broker")
	}
}

func TestBrokerWaitEnv(t *testing.T) {
	t.Setenv("LOOPD_BROKER_WAIT", "")
	if d := brokerWait(); d != brokerWaitDefault {
		t.Errorf("unset LOOPD_BROKER_WAIT = %v, want the default %v", d, brokerWaitDefault)
	}
	t.Setenv("LOOPD_BROKER_WAIT", "45s")
	if d := brokerWait(); d != 45*time.Second {
		t.Errorf("LOOPD_BROKER_WAIT=45s = %v", d)
	}
	t.Setenv("LOOPD_BROKER_WAIT", "not-a-duration")
	if d := brokerWait(); d != brokerWaitDefault {
		t.Errorf("unparsable LOOPD_BROKER_WAIT = %v, want the default", d)
	}
	t.Setenv("LOOPD_BROKER_WAIT", "0s")
	if d := brokerWait(); d != 0 {
		t.Errorf("LOOPD_BROKER_WAIT=0s = %v, want 0 (single attempt)", d)
	}
}