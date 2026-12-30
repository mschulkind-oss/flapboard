package index

import (
	"encoding/json"
	"errors"
	"maps"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// SetEventPublisher registers the post-commit hook that every ordinary event write
// invokes after its transaction commits and Index.mu is released, but before the
// event lock is released. Publishing under the event lock keeps bus publication in
// events.seq order across concurrent writers.
func (idx *Index) SetEventPublisher(fn func(evs ...model.Event)) {
	idx.eventMu.Lock()
	defer idx.eventMu.Unlock()
	idx.publisher = fn
}

// publish runs the registered publisher. The caller holds eventMu for writing. Only persisted
// events (Seq > 0 and an Epoch stamp) are delivered; anything else never reached the events
// table, so subscribers would see a sequence and epoch that cannot be replayed.
func (idx *Index) publish(evs ...model.Event) {
	if idx.publisher == nil || len(evs) == 0 {
		return
	}
	persisted := make([]model.Event, 0, len(evs))
	for _, ev := range evs {
		if ev.Seq > 0 && ev.Epoch != "" {
			persisted = append(persisted, ev)
		}
	}
	if len(persisted) > 0 {
		idx.publisher(persisted...)
	}
}

// EventSnapshot is a consistent view of the event log: the epoch, head seq, and an
// optional replay all read under one hold of the event lock.
type EventSnapshot struct {
	Epoch   string
	HeadSeq int64
}

// ReadEventSnapshot reads Epoch and HeadSeq, then calls replay (which may call the
// provided eventsSince) under one read hold of the event lock, so no event write
// can fall between them.
func (idx *Index) ReadEventSnapshot(replay func(snap EventSnapshot, eventsSince func(int64, EventFilter) ([]model.Event, error)) error) (EventSnapshot, error) {
	idx.eventMu.RLock()
	defer idx.eventMu.RUnlock()
	idx.mu.RLock()
	epoch := idx.epoch
	idx.mu.RUnlock()
	head, err := idx.headSeq()
	if err != nil {
		return EventSnapshot{}, err
	}
	snap := EventSnapshot{Epoch: epoch, HeadSeq: head}
	if replay != nil {
		if err := replay(snap, idx.eventsSince); err != nil {
			return EventSnapshot{}, err
		}
	}
	return snap, nil
}

// EventBatch holds the event lock for writing across several index transactions so
// that a composite write (a comment and a ticket update) can commit its events back
// to back and publish them as one group. Writes made through the batch do not
// publish until Release. Ordinary event writes, Rebuild, and every events-table read
// wait until Release; ordinary ticket and comment reads do not.
type EventBatch struct {
	idx      *Index
	groups   [][]model.Event
	released bool
}

// ErrBatchReleased is returned by EventBatch methods called after Release.
var ErrBatchReleased = errors.New("event batch already released")

// BeginEventBatch takes the event lock for writing. The caller must call Release.
func (idx *Index) BeginEventBatch() *EventBatch {
	idx.eventMu.Lock()
	return &EventBatch{idx: idx}
}

// AddCommentAndEvent is Index.AddCommentAndEvent without taking the event lock or publishing.
func (b *EventBatch) AddCommentAndEvent(t model.Ticket, c model.Comment, ev model.Event, idempotencyKey string) (model.Event, error) {
	if b.released {
		return model.Event{}, ErrBatchReleased
	}
	ev, err := b.idx.addCommentAndEvent(t, c, ev, idempotencyKey)
	if err == nil {
		b.groups = append(b.groups, []model.Event{ev})
	}
	return ev, err
}

// UpsertTicketAndEvent is Index.UpsertTicketAndEvent without taking the event lock or publishing.
func (b *EventBatch) UpsertTicketAndEvent(t model.Ticket, ev model.Event, idempotencyKey string) (model.Event, error) {
	if b.released {
		return model.Event{}, ErrBatchReleased
	}
	ev, err := b.idx.upsertTicketAndEvent(t, ev, idempotencyKey)
	if err == nil {
		b.groups = append(b.groups, []model.Event{ev})
	}
	return ev, err
}

// BatchMarker builds the additive payload.batch record stored on each event of a batch.
func BatchMarker(id string, index, size int) map[string]any {
	return map[string]any{"id": id, "index": index, "size": size}
}

// CommitBatchPair upserts t and, in one transaction, tags first (an event this batch
// already committed) with payload.batch index 0 and appends second tagged index 1,
// so both sit at consecutive seqs. When other events were committed through the
// batch after first, first's row is deleted and re-appended after them (no reader
// can have seen it, because the event lock has been held since it was written).
// On failure the transaction rolls back and first stays untagged at its seq.
func (b *EventBatch) CommitBatchPair(t model.Ticket, first, second model.Event, batchID string) (model.Event, model.Event, error) {
	if b.released {
		return model.Event{}, model.Event{}, ErrBatchReleased
	}
	pos := -1
	for i, g := range b.groups {
		if len(g) == 1 && g[0].Seq == first.Seq {
			pos = i
		}
	}
	if pos < 0 {
		return model.Event{}, model.Event{}, errors.New("batch pair: first event was not committed through this batch")
	}
	idx := b.idx
	idx.mu.Lock()
	defer idx.mu.Unlock()

	tx, err := idx.db.Begin()
	if err != nil {
		return model.Event{}, model.Event{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertTicketTx(tx, t); err != nil {
		return model.Event{}, model.Event{}, err
	}
	comments, err := loadCommentsTx(tx, t.ID)
	if err != nil {
		return model.Event{}, model.Event{}, err
	}
	if err := rebuildFTSTx(tx, t, comments); err != nil {
		return model.Event{}, model.Event{}, err
	}

	tagged := first
	tagged.Payload = maps.Clone(first.Payload)
	if tagged.Payload == nil {
		tagged.Payload = map[string]any{}
	}
	tagged.Payload["batch"] = BatchMarker(batchID, 0, 2)
	if pos == len(b.groups)-1 {
		payloadJSON, err := json.Marshal(tagged.Payload)
		if err != nil {
			return model.Event{}, model.Event{}, err
		}
		if _, err := tx.Exec(`UPDATE events SET payload_json = ? WHERE seq = ?`, string(payloadJSON), first.Seq); err != nil {
			return model.Event{}, model.Event{}, err
		}
	} else {
		if _, err := tx.Exec(`DELETE FROM events WHERE seq = ?`, first.Seq); err != nil {
			return model.Event{}, model.Event{}, err
		}
		tagged.Seq = 0
		tagged, err = appendEventTx(tx, tagged)
		if err != nil {
			return model.Event{}, model.Event{}, err
		}
	}

	second.Epoch = idx.epoch
	populateEventProvenance(&second, t)
	second.Payload = maps.Clone(second.Payload)
	if second.Payload == nil {
		second.Payload = map[string]any{}
	}
	second.Payload["batch"] = BatchMarker(batchID, 1, 2)
	second, err = appendEventTx(tx, second)
	if err != nil {
		return model.Event{}, model.Event{}, err
	}
	if err := deleteDeferralsForEventTx(tx, second); err != nil {
		return model.Event{}, model.Event{}, err
	}
	if err := tx.Commit(); err != nil {
		return model.Event{}, model.Event{}, err
	}
	idx.maybeCheckpointLocked()

	b.groups = append(b.groups[:pos], b.groups[pos+1:]...)
	b.groups = append(b.groups, []model.Event{tagged, second})
	return tagged, second, nil
}

// Release publishes every group committed through the batch in seq order (a tagged
// pair as one group), then releases the event lock. It is safe to call twice.
func (b *EventBatch) Release() {
	if b.released {
		return
	}
	b.released = true
	defer b.idx.eventMu.Unlock()
	for _, g := range b.groups {
		b.idx.publish(g...)
	}
}

// AppendEvent is Index.AppendEvent without taking the event lock or publishing. The
// event is published with the batch's other groups on Release, in seq order.
func (b *EventBatch) AppendEvent(ev model.Event) (model.Event, error) {
	if b.released {
		return model.Event{}, ErrBatchReleased
	}
	ev, err := b.idx.appendEvent(ev)
	if err == nil {
		b.groups = append(b.groups, []model.Event{ev})
	}
	return ev, err
}
