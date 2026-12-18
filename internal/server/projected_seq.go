package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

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
			Gate:                 snapGate,
		}
		for i, ev := range readable {
			pseq := int64(i + 1)
			ev.Seq = pseq
			ev.Epoch = projEpoch
			out.Readable = append(out.Readable, ev)
			out.ProjectedSeqByGlobal[curGlobalSeqs[i]] = pseq
			if ev.TicketID != "" {
				out.LatestProjectedSeq[ev.TicketID] = pseq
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
