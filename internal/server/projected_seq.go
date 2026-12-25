package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/policy"
)

// projectedMaxAttempts bounds the epoch-stability retry loop in projectedEventLog.
const projectedMaxAttempts = 8

// projectedSeqState is the in-memory projected sequence state for one canonical caller identity (D10).
// readableSeqs lists the global sequence numbers of readable events in ascending order; gen bumps on
// every non-append-only readability change or observed mode switch.
type projectedSeqState struct {
	baseEpoch    string
	gen          uint64
	readableSeqs []int64
	invalidated  bool
}

// projectedLog is one caller's projected view of the event log for a single request.
type projectedLog struct {
	BaseEpoch            string
	Epoch                string
	VisibleHead          int64
	LastGlobalSeq        int64
	Readable             []model.Event
	ProjectedSeqByGlobal map[int64]int64
	LatestProjectedSeq   map[string]int64
	ExpiredProjectedSeq  map[string]map[string]int64
	Gate                 *readGate
	LoadErr              bool
	NotProjected         bool
}

// projectedCallerKey canonically identifies a caller for projected sequence state. Slice order of
// Projects and Bindings is ignored; a nil bound is distinct from an empty non-nil bound.
func projectedCallerKey(p policy.Principal, bound []string) string {
	projects := slices.Clone(p.Projects)
	slices.Sort(projects)
	bindings := make([]string, 0, len(p.Bindings))
	for _, b := range p.Bindings {
		bindings = append(bindings, b.Key())
	}
	slices.Sort(bindings)
	boundKey := "nil"
	if bound != nil {
		b := slices.Clone(bound)
		slices.Sort(b)
		boundKey = "[" + strings.Join(b, ",") + "]"
	}
	return fmt.Sprintf("%q|%q|%q|%q|%q|%t|[%s]|[%s]|%s",
		string(p.Kind), p.ID, p.ScopeProject, p.Jail, p.TokenName, p.IsHuman,
		strings.Join(projects, ","), strings.Join(bindings, ","), boundKey)
}

// projectedBootID lazily returns the random hex boot identifier used in projected epochs. It contains
// no ':' so cursors remain parseable. Callers must hold projectedSeqMu.
func (s *Server) projectedBootID() string {
	if s.projBootID == "" {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			panic(fmt.Sprintf("projected boot id: %v", err))
		}
		s.projBootID = hex.EncodeToString(b[:])
	}
	return s.projBootID
}

// failClosedEpoch is the opaque cursor epoch every catalog-error path reports (D12) in place of the raw
// hub epoch, which an audience caller must never see while the catalog cannot be read. It pairs with
// head_seq 0 on SSE resync frames and /v1/health, and /v1/attention returns it with empty items.
const failClosedEpoch = "catalog-unavailable"

// projectedAttemptHook is a test seam: when set, projectedEventLog runs it once per attempt right after
// reading the hub epoch, so a test can move the epoch and force the retry loop to exhaust. Nil in production.
var projectedAttemptHook func()

// projectedEventLog computes caller p's projected event log. It holds projectedSeqMu across the whole
// call and retries (bounded) while the hub epoch changes underneath it, failing closed on exhaustion.
// allowAnonSharing lets anonymous callers on hubs with audience sharing receive a projected view.
func (s *Server) projectedEventLog(p policy.Principal, bound []string, allowAnonSharing bool) (projectedLog, error) {
	s.projectedSeqMu.Lock()
	defer s.projectedSeqMu.Unlock()
	if s.projectedSeq == nil {
		s.projectedSeq = make(map[string]*projectedSeqState)
	}
	key := projectedCallerKey(p, bound)
	var lastGate *readGate
	for attempt := 0; attempt < projectedMaxAttempts; attempt++ {
		curEpoch := s.hub.Epoch()
		if projectedAttemptHook != nil {
			projectedAttemptHook()
		}
		snapGate := s.buildReadGate(p, bound)
		lastGate = snapGate
		if snapGate.loadErr {
			return projectedLog{BaseEpoch: curEpoch, Gate: snapGate, LoadErr: true}, nil
		}
		useProjected := snapGate.anyAudienceView() ||
			(allowAnonSharing && snapGate.principal.Kind == policy.PrincipalAnonymous && snapGate.anyProjectHasAudienceSharing())
		if !useProjected {
			if st := s.projectedSeq[key]; st != nil && st.baseEpoch == curEpoch {
				st.invalidated = true
			}
			return projectedLog{BaseEpoch: curEpoch, Gate: snapGate, NotProjected: true}, nil
		}
		events, err := s.hub.Index().EventsSince(0, index.EventFilter{})
		if err != nil {
			return projectedLog{BaseEpoch: s.hub.Epoch(), Gate: snapGate}, err
		}
		if s.hub.Epoch() != curEpoch {
			continue
		}
		var lastGlobalSeq int64
		var curGlobalSeqs []int64
		var readable []model.Event
		for _, ev := range events {
			if ev.Epoch != curEpoch {
				continue
			}
			lastGlobalSeq = ev.Seq
			if s.eventReadable(snapGate, ev) {
				curGlobalSeqs = append(curGlobalSeqs, ev.Seq)
				readable = append(readable, ev)
			}
		}
		if s.hub.Epoch() != curEpoch {
			continue
		}
		st := s.projectedSeq[key]
		if st == nil || st.baseEpoch != curEpoch {
			st = &projectedSeqState{baseEpoch: curEpoch, gen: 1, readableSeqs: curGlobalSeqs}
			s.projectedSeq[key] = st
		} else if !st.invalidated && len(curGlobalSeqs) >= len(st.readableSeqs) &&
			slices.Equal(curGlobalSeqs[:len(st.readableSeqs)], st.readableSeqs) {
			st.readableSeqs = curGlobalSeqs
		} else {
			st.gen++
			st.invalidated = false
			st.readableSeqs = curGlobalSeqs
		}
		projEpoch := fmt.Sprintf("%s-p%s-%d", curEpoch, s.projectedBootID(), st.gen)
		out := projectedLog{
			BaseEpoch:            curEpoch,
			Epoch:                projEpoch,
			VisibleHead:          int64(len(readable)),
			LastGlobalSeq:        lastGlobalSeq,
			ProjectedSeqByGlobal: make(map[int64]int64, len(readable)),
			LatestProjectedSeq:   make(map[string]int64),
			ExpiredProjectedSeq:  make(map[string]map[string]int64),
			Gate:                 snapGate,
		}
		for i, ev := range readable {
			pseq := int64(i + 1)
			ev.Seq = pseq
			ev.Epoch = projEpoch
			out.Readable = append(out.Readable, ev)
			out.ProjectedSeqByGlobal[curGlobalSeqs[i]] = pseq
			if ev.TicketID != "" {
				if ev.Type == model.AttentionDeferralExpiredEventType {
					if fp, _ := ev.Payload["for_project"].(string); fp != "" {
						fp = strings.ToLower(strings.TrimSpace(fp))
						if out.ExpiredProjectedSeq[fp] == nil {
							out.ExpiredProjectedSeq[fp] = make(map[string]int64)
						}
						out.ExpiredProjectedSeq[fp][ev.TicketID] = pseq
					}
				} else {
					out.LatestProjectedSeq[ev.TicketID] = pseq
				}
			}
		}
		return out, nil
	}
	return projectedLog{BaseEpoch: s.hub.Epoch(), Gate: lastGate}, errors.New("event epoch unstable during rebuild")
}

// invalidateProjectedSeq marks caller p's projected state invalidated for the current epoch, so the next
// projection bumps gen.
func (s *Server) invalidateProjectedSeq(p policy.Principal, bound []string) {
	s.projectedSeqMu.Lock()
	defer s.projectedSeqMu.Unlock()
	if st := s.projectedSeq[projectedCallerKey(p, bound)]; st != nil && st.baseEpoch == s.hub.Epoch() {
		st.invalidated = true
	}
}

// checkProjectedStreamMode reports whether caller p is currently in audience (projected) mode. Observing
// non-audience mode invalidates its projected state. It returns false without touching state on loadErr.
func (s *Server) checkProjectedStreamMode(p policy.Principal, bound []string) bool {
	s.projectedSeqMu.Lock()
	defer s.projectedSeqMu.Unlock()
	live := s.buildReadGate(p, bound)
	if live.loadErr {
		return false
	}
	if !live.anyAudienceView() {
		if st := s.projectedSeq[projectedCallerKey(p, bound)]; st != nil {
			st.invalidated = true
		}
		return false
	}
	return true
}

// writeSSEHeaders writes the event-stream response headers and status.
func writeSSEHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
}

// writeSSEResync emits a resync_required frame carrying the sequence space the client must resume in.
func writeSSEResync(w http.ResponseWriter, epoch string, headSeq int64) {
	payload, _ := json.Marshal(map[string]any{"epoch": epoch, "head_seq": headSeq})
	_, _ = fmt.Fprintf(w, "event: resync_required\ndata: %s\n\n", payload)
}

// streamProjectedEvents serves GET /v1/events for a caller whose gate selects an audience view (D10). Every
// cursor and sequence is in the caller's projected space, independent of the request's query filters, so
// the stream never reveals hidden events or global sequence numbers.
func (s *Server) streamProjectedEvents(w http.ResponseWriter, r *http.Request, flusher http.Flusher,
	p policy.Principal, bound []string, ef index.EventFilter, requestedTypes []string,
	sinceEpoch string, sinceSeq int64, hasSince bool) {
	if len(ef.ForProjects) > 0 {
		if subTopics, err := s.hub.Index().SubscribedTopics(ef.ForProjects); err == nil && len(subTopics) > 0 {
			topics := slices.Clone(ef.ForTopics)
			topics = append(topics, subTopics...)
			slices.Sort(topics)
			ef.ForTopics = slices.Compact(topics)
		}
	}

	// Subscribe before reading the log so events appended in between are seen live (deduplicated by lastGlobalSeq).
	sub, err := s.hub.SubscribeGroups(r.Context(), index.EventFilter{}, "", 0, false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "subscribe_failed", err.Error())
		return
	}
	defer sub.Cancel()

	log, err := s.projectedEventLog(p, bound, false)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "subscribe_failed", err.Error())
		return
	}
	if log.LoadErr || log.NotProjected {
		// The catalog failed or the caller left audience mode mid-request: close so the client reconnects.
		writeSSEHeaders(w)
		if log.LoadErr && hasSince && ((sinceEpoch != "" && sinceEpoch != failClosedEpoch) || sinceSeq > 0) {
			writeSSEResync(w, failClosedEpoch, 0)
		}
		flusher.Flush()
		return
	}

	curEpoch := log.BaseEpoch
	streamEpoch := log.Epoch
	// With a cursor, replay comes from this log, so live events it already counted are
	// skipped. Without one there is no replay, so every live event after Subscribe is
	// delivered (a batch committed before this read would otherwise be lost to both).
	var lastGlobalSeq int64
	if hasSince {
		lastGlobalSeq = log.LastGlobalSeq
	}

	resyncRequired := false
	var replay []model.Event
	if hasSince {
		switch {
		case sinceEpoch != "" && sinceEpoch != streamEpoch:
			resyncRequired = true
		case sinceSeq > log.VisibleHead:
			resyncRequired = true
			replay = filterProjectedReplay(log.Readable, 0, ef)
		default:
			replay = filterProjectedReplay(log.Readable, sinceSeq, ef)
		}
	}

	writeSSEHeaders(w)
	if resyncRequired {
		writeSSEResync(w, streamEpoch, log.VisibleHead)
	}
	i := 0
	for _, run := range batchRuns(replay) {
		var survivors []model.Event
		for _, ev := range run {
			if s.sseBeforeReplayEvent != nil {
				s.sseBeforeReplayEvent(i)
			}
			i++
			// Re-check visibility for every replayed event. A withdrawal, opt-out, or verification change bumps
			// the projected epoch, so the stream closes here instead of sending events its first gate admitted.
			now, err := s.projectedEventLog(p, bound, false)
			if err != nil || now.LoadErr || now.NotProjected || now.Epoch != streamEpoch || !s.eventReadable(now.Gate, ev) {
				flusher.Flush()
				return
			}
			out := now.Gate.sanitizeEvent(ev)
			if !typeRequested(requestedTypes, ev, out) {
				continue
			}
			survivors = append(survivors, out)
		}
		writeSSEBatch(w, survivors)
	}
	// End of replay (see handleEvents).
	writeSSEKeepalive(w)
	flusher.Flush()

	ticker := time.NewTicker(s.opts.HeartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case group, open := <-sub.Live:
			if !open {
				return
			}
			// Check every event of a published group before writing any of it, and write a
			// pending resync once, ahead of the group's surviving events.
			var survivors []model.Event
			var resync *projectedResync
			for _, ev := range group {
				if ev.Seq == 0 {
					// Unpersisted control events carry no global sequence; they are relayed with Seq 0.
					if ev.Epoch != "" && ev.Epoch != curEpoch && ev.Epoch == s.hub.Epoch() {
						curEpoch = ev.Epoch
						lastGlobalSeq = 0
					}
					if !ef.Matches(ev) || s.hub.TicketWatchSuppresses(ef, ev) {
						if !s.checkProjectedStreamMode(p, bound) {
							return
						}
						continue
					}
					logNow, err := s.projectedEventLog(p, bound, false)
					if err != nil || logNow.LoadErr || logNow.NotProjected {
						return
					}
					if logNow.BaseEpoch != curEpoch {
						curEpoch = logNow.BaseEpoch
						lastGlobalSeq = 0
					}
					if !s.eventReadable(logNow.Gate, ev) {
						continue
					}
					out := logNow.Gate.sanitizeEvent(ev)
					out.Epoch = logNow.Epoch
					out.Seq = 0
					if !typeRequested(requestedTypes, ev, out) {
						continue
					}
					if logNow.Epoch != streamEpoch {
						resync = &projectedResync{epoch: logNow.Epoch, head: logNow.VisibleHead}
						streamEpoch = logNow.Epoch
					}
					survivors = append(survivors, out)
					continue
				}

				if ev.Epoch != curEpoch {
					if ev.Epoch != s.hub.Epoch() {
						// Stale pre-reindex event: the mode check decides whether the stream may continue.
						if !s.checkProjectedStreamMode(p, bound) {
							return
						}
						continue
					}
					curEpoch = ev.Epoch
					lastGlobalSeq = 0
				} else if ev.Seq <= lastGlobalSeq {
					// Already counted in the projected log (queued between Subscribe and the log read).
					if !s.checkProjectedStreamMode(p, bound) {
						return
					}
					continue
				}
				lastGlobalSeq = ev.Seq
				if !ef.Matches(ev) || s.hub.TicketWatchSuppresses(ef, ev) {
					if !s.checkProjectedStreamMode(p, bound) {
						return
					}
					continue
				}
				logNow, err := s.projectedEventLog(p, bound, false)
				if err != nil || logNow.LoadErr || logNow.NotProjected || logNow.BaseEpoch != ev.Epoch {
					return
				}
				evSeq, ok := logNow.ProjectedSeqByGlobal[ev.Seq]
				if !ok {
					continue
				}
				out := logNow.Gate.sanitizeEvent(ev)
				out.Epoch = logNow.Epoch
				out.Seq = evSeq
				if !typeRequested(requestedTypes, ev, out) {
					continue
				}
				if logNow.Epoch != streamEpoch {
					resync = &projectedResync{epoch: logNow.Epoch, head: logNow.VisibleHead}
					streamEpoch = logNow.Epoch
				}
				survivors = append(survivors, out)
			}
			if resync != nil {
				writeSSEResync(w, resync.epoch, resync.head)
			}
			if resync == nil && len(survivors) == 0 {
				continue
			}
			writeSSEBatch(w, survivors)
			flusher.Flush()
		}
	}
}

// projectedResync is a resync_required frame held until a live group is checked.
type projectedResync struct {
	epoch string
	head  int64
}

// filterProjectedReplay returns readable events with projected Seq > afterSeq that match the filter.
func filterProjectedReplay(readable []model.Event, afterSeq int64, ef index.EventFilter) []model.Event {
	var out []model.Event
	for _, ev := range readable {
		if ev.Seq > afterSeq && ef.Matches(ev) {
			out = append(out, ev)
		}
	}
	return out
}
