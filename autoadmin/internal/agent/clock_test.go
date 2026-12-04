package agent

import (
	"testing"
	"time"

	"autoadmin/internal/agent/pb"
)

func TestMeasureClockSeparatesLatencyFromOffset(t *testing.T) {
	sent := time.Now()
	for _, tt := range []struct {
		offset, elapsed time.Duration
		status          string
	}{
		{0, time.Second, "normal"},
		{5 * time.Second, 200 * time.Millisecond, "warning"},
		{-5 * time.Second, 200 * time.Millisecond, "warning"},
		{20 * time.Second, 200 * time.Millisecond, "critical"},
		{-30 * time.Second, 200 * time.Millisecond, "critical"},
		{25 * time.Second, time.Second + time.Millisecond, ""},
	} {
		sample := measureClock(sent, sent.Add(tt.elapsed), sent.Add(tt.elapsed/2+tt.offset).UnixNano())
		if tt.status == "" {
			if sample != nil {
				t.Fatalf("slow probe produced a clock sample: %+v", sample)
			}
			continue
		}
		if sample == nil || sample.Status != tt.status || sample.OffsetMS != tt.offset.Milliseconds() {
			t.Fatalf("offset %v, RTT %v: got %+v, want %s", tt.offset, tt.elapsed, sample, tt.status)
		}
	}
}

func TestClockSampleBelongsToCurrentSession(t *testing.T) {
	now := time.Now()
	sess := &session{clock: sessionClock{sentAt: now, sequence: 2}}
	gateway := NewGateway(nil, nil)
	gateway.sessions["host"] = sess
	reply := &pb.ClockProbeReply{Sequence: 1, UnixNano: now.Add(25 * time.Second).UnixNano()}
	sess.acceptClockReply(reply, now)
	if online, clock := gateway.Presence("host"); !online || clock != nil {
		t.Fatalf("old probe reply must not publish a sample: %t %+v", online, clock)
	}
	reply.Sequence = 2
	sess.acceptClockReply(reply, now)
	if online, clock := gateway.Presence("host"); !online || clock == nil || clock.OffsetMS != 25000 {
		t.Fatalf("current probe must publish a sample: %t %+v", online, clock)
	}
	sess.clock.elapsedAt = now.Add(-clockMaxAge - time.Second)
	if online, clock := gateway.Presence("host"); !online || clock != nil {
		t.Fatalf("stale sample must not persist: %t %+v", online, clock)
	}
	sess.clock.elapsedAt = now
	gateway.sessions["host"] = &session{}
	if online, clock := gateway.Presence("host"); !online || clock != nil {
		t.Fatalf("new connection must not inherit the previous sample: %t %+v", online, clock)
	}
}
