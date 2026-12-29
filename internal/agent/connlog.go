package agent

import (
	"context"
	"time"

	"ctlvps/internal/agentproto"
)

// connlogLoop uploads buffered connection events.
func (a *Agent) connlogLoop(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	var lastFlush time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.mu.Lock()
		ds := a.desired
		a.mu.Unlock()
		if ds == nil || !ds.Connlog.Enabled {
			continue
		}
		batch := ds.Connlog.BatchSize
		if batch <= 0 {
			batch = 500
		}
		batch = min(batch, 500)
		flush := time.Duration(ds.Connlog.FlushSec) * time.Second
		if flush <= 0 {
			flush = 30 * time.Second
		}
		pending, _ := a.Tail.Pending()
		if a.PrivateTail != nil && (a.Tail.Queue == nil || a.PrivateTail.Queue != a.Tail.Queue) {
			p, _ := a.PrivateTail.Pending()
			pending += p
		}
		if pending == 0 || (pending < batch && time.Since(lastFlush) < flush) {
			continue
		}
		events := a.Tail.Take(max(1, batch/2))
		if a.PrivateTail != nil && (a.Tail.Queue == nil || a.PrivateTail.Queue != a.Tail.Queue) && len(events) < batch {
			events = append(events, a.PrivateTail.Take(batch-len(events))...)
		}
		if len(events) < batch {
			events = append(events, a.Tail.Take(batch-len(events))...)
		}
		a.stateMu.Lock()
		seq := a.State.ConnlogSeq + 1
		a.stateMu.Unlock()
		ack, err := a.Client.UploadConnlog(ctx, agentproto.ConnlogBatch{Seq: seq, Events: events})
		if err != nil {
			a.Tail.Requeue(events)
			a.Logger.Warn("connlog upload failed", "err", err)
			continue
		}
		a.stateMu.Lock()
		a.State.ConnlogSeq = max(seq, ack.AcceptedSeq)
		_ = a.State.Save(a.StateDir)
		a.stateMu.Unlock()
		lastFlush = time.Now()
	}
}
