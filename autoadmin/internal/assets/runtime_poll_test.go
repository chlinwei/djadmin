package assets

import (
	"context"
	"sync"
	"testing"
	"time"

	db "autoadmin/internal/platform/database/generated"
)

func TestScheduledDeploymentChecksSerializeEachHost(t *testing.T) {
	targets := []db.ListScheduledDeploymentChecksRow{
		{ID: 1, HostID: 10}, {ID: 2, HostID: 10}, {ID: 3, HostID: 20},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	var mu sync.Mutex
	var completed []int64
	secondHost := make(chan struct{})
	pollDeploymentHosts(ctx, ctx, targets, func(ctx context.Context, id int64) {
		switch id {
		case 1:
			// A stalled host must not block a different host's check.
			select {
			case <-secondHost:
			case <-ctx.Done():
			}
		case 2:
			mu.Lock()
			if len(completed) != 2 || completed[1] != 1 {
				t.Error("second check on the same host started before the first finished")
			}
			mu.Unlock()
		}
		mu.Lock()
		completed = append(completed, id)
		mu.Unlock()
		if id == 3 {
			close(secondHost)
		}
	})
	if len(completed) != len(targets) {
		t.Fatalf("did not check all deployments: %v", completed)
	}
}
