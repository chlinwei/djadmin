package agent

import (
	"log/slog"
	"time"

	"autoadmin/internal/agent/pb"
)

const (
	clockInterval = time.Minute
	clockMaxAge   = 2*clockInterval + 30*time.Second
	clockMaxRTT   = time.Second
)

type ClockSample struct {
	OffsetMS   int64     `json:"offset_ms"`
	RTTMS      int64     `json:"rtt_ms"`
	MeasuredAt time.Time `json:"measured_at"`
	Status     string    `json:"status"`
}

type sessionClock struct {
	sequence  uint64
	sentAt    time.Time
	sample    *ClockSample
	elapsedAt time.Time
}

func (gateway *Gateway) Presence(instanceName string) (bool, *ClockSample) {
	if gateway == nil || instanceName == "" {
		return false, nil
	}
	gateway.mu.RLock()
	defer gateway.mu.RUnlock()
	sess := gateway.sessions[instanceName]
	if sess == nil {
		return false, nil
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.clock.sample == nil || time.Since(sess.clock.elapsedAt) > clockMaxAge {
		return true, nil
	}
	return true, sess.clock.sample
}

func (sess *session) probeClock(done <-chan struct{}) {
	ticker := time.NewTicker(clockInterval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		default:
		}
		// Best effort: never queue a probe behind an existing stream write.
		if sess.sendMu.TryLock() {
			sess.mu.Lock()
			sess.clock.sequence++
			sequence := sess.clock.sequence
			sess.clock.sentAt = time.Now()
			sess.mu.Unlock()
			err := sess.stream.Send(&pb.ServerFrame{Payload: &pb.ServerFrame_ClockProbe{
				ClockProbe: &pb.ClockProbe{Sequence: sequence},
			}})
			sess.sendMu.Unlock()
			if err != nil {
				slog.Debug("agent clock probe stopped", "instance_name", sess.instanceName, "err", err)
				return
			}
		}
		select {
		case <-done:
			return
		case <-ticker.C:
		}
	}
}

func (sess *session) acceptClockReply(reply *pb.ClockProbeReply, received time.Time) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	clock := &sess.clock
	if clock.sentAt.IsZero() || clock.sequence != reply.GetSequence() {
		return
	}
	sent := clock.sentAt
	clock.sentAt = time.Time{}
	clock.sample = measureClock(sent, received, reply.GetUnixNano())
	clock.elapsedAt = received
}

func measureClock(sent, received time.Time, agentUnixNano int64) *ClockSample {
	rtt := received.Sub(sent)
	// Reject slow samples and a wall-clock step during the server-side interval.
	if wallDelta := received.Round(0).Sub(sent.Round(0)) - rtt; agentUnixNano <= 0 ||
		rtt < 0 || rtt > clockMaxRTT || wallDelta < -50*time.Millisecond || wallDelta > 50*time.Millisecond {
		return nil
	}
	offset := time.Unix(0, agentUnixNano).Sub(sent.Add(rtt / 2))
	status := "normal"
	switch {
	case offset >= 20*time.Second || offset <= -30*time.Second:
		status = "critical"
	case offset >= 5*time.Second || offset <= -5*time.Second:
		status = "warning"
	}
	return &ClockSample{OffsetMS: offset.Milliseconds(), RTTMS: rtt.Milliseconds(), MeasuredAt: received.UTC(), Status: status}
}
