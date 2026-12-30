package hub

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cskr/pubsub/v2"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/lifecycle"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// Architecture and invariants: docs/reference/sidings-upstream-github-feedback/README.md

const (
	eventTopic           = "events"
	outboxPublishTimeout = 30 * time.Second
)

// ErrOutboxConflict is returned when an outbox comment is already settled or has an action in flight.
var ErrOutboxConflict = errors.New("outbox comment is already settled or in flight")

// ErrRequestUnfulfilled is returned when a request is set to resolved without a fulfilling latest outcome.
var ErrRequestUnfulfilled = errors.New("request is unfulfilled")

// FileRequestInput files a human request: an ordinary ticket with a request record.
type FileRequestInput struct {
	Ticket    CreateTicketInput
	Type      string // decision | approval
	Principal string // recording principal ID, never taken from Actor
}

// FileRequest files a human request through CreateTicket's validation, indexing and events.
// The request's requester is the supplied principal.
func (h *Hub) FileRequest(in FileRequestInput) (model.Ticket, bool, error) {
	if strings.TrimSpace(in.Principal) == "" {
		return model.Ticket{}, false, fmt.Errorf("principal is required")
	}
	if err := model.ValidateRequestType(in.Type); err != nil {
		return model.Ticket{}, false, err
	}
	proj := strings.TrimSpace(in.Ticket.Project)
	if proj == "" || strings.EqualFold(proj, model.InboxProject) {
		return model.Ticket{}, false, fmt.Errorf("a request must be filed in an adopted project other than %q", model.InboxProject)
	}
	req := &model.HumanRequest{Type: in.Type, Requester: in.Principal, FiledAt: time.Now().UTC()}
	if strings.TrimSpace(in.Ticket.Principal) == "" {
		in.Ticket.Principal = in.Principal
	}
	return h.createTicket(in.Ticket, req)
}

// idempotencyKindConflict reports a key replayed across an ordinary write and a
// request or response write, which must never succeed as a replay of the other.
func idempotencyKindConflict(key string) error {
	return fmt.Errorf("idempotency key %q was already used for a different kind of write (request or response versus ordinary)", key)
}

// RecordResponseInput records an answer to a request as an ordinary comment with a response record.
type RecordResponseInput struct {
	Comment    AddCommentInput
	Outcome    string
	Respondent string
	Principal  string // recording principal ID, never taken from Actor
	// KeepOpen leaves the ticket's status unchanged even when the outcome would otherwise
	// resolve or wontfix it. The default (false) applies model.DecideRequestTransition.
	KeepOpen bool
}

// ResponseResult is a recorded response: its comment, the ticket after the write, whether it
// was a replay, and whether the response changed the ticket's status.
type ResponseResult struct {
	Ticket       model.Ticket
	Comment      model.Comment
	Replayed     bool
	Transitioned bool
}

// responseDecision carries one response's status decision. decide records the ticket it reads
// under MarkdownStore.mu, so the transition and its previous state come from the same canonical read.
type responseDecision struct {
	keepOpen     bool
	reqType      string
	outcome      string
	prevStatus   string
	prevReq      *model.HumanRequest
	transitioned bool
}

func (rd *responseDecision) decide(t model.Ticket, r model.RequestResponse) (string, bool, error) {
	if t.Request == nil {
		return "", false, fmt.Errorf("ticket %s has no request record", t.ID)
	}
	rd.prevStatus, rd.prevReq = t.Status, t.Request
	return model.DecideRequestTransition(t.Request.Type, r.Outcome, rd.keepOpen)
}

// RecordResponse records a response to a request and, in the same canonical store write,
// applies the status transition its outcome implies unless KeepOpen is set.
func (h *Hub) RecordResponse(id string, in RecordResponseInput) (model.Ticket, model.Comment, bool, error) {
	res, err := h.RecordResponseResult(id, in)
	return res.Ticket, res.Comment, res.Replayed, err
}

// RecordResponseResult is RecordResponse with the transition outcome reported.
func (h *Hub) RecordResponseResult(id string, in RecordResponseInput) (ResponseResult, error) {
	h.responseMu.Lock()
	defer h.responseMu.Unlock()
	if strings.TrimSpace(in.Principal) == "" {
		return ResponseResult{}, fmt.Errorf("principal is required")
	}
	if strings.TrimSpace(in.Respondent) == "" {
		return ResponseResult{}, fmt.Errorf("respondent is required")
	}
	vis := strings.TrimSpace(in.Comment.Visibility)
	if vis == "" {
		vis = model.VisibilityInternal
	}
	if vis != model.VisibilityInternal {
		return ResponseResult{}, fmt.Errorf("responses are always internal; visibility %q is not allowed", in.Comment.Visibility)
	}
	in.Comment.Visibility = vis
	existing, _, err := h.GetTicket(id, in.Comment.ScopeProject)
	if err != nil {
		return ResponseResult{}, err
	}
	if existing.Request == nil {
		return ResponseResult{}, fmt.Errorf("ticket %s has no request record", existing.ID)
	}
	if err := model.ValidateResponseOutcome(existing.Request.Type, in.Outcome); err != nil {
		return ResponseResult{}, err
	}
	if _, _, err := model.DecideRequestTransition(existing.Request.Type, in.Outcome, in.KeepOpen); err != nil {
		return ResponseResult{}, err
	}
	resp := &model.RequestResponse{Outcome: in.Outcome, Respondent: strings.TrimSpace(in.Respondent), Recorder: in.Principal}
	rd := &responseDecision{keepOpen: in.KeepOpen, reqType: existing.Request.Type, outcome: in.Outcome}
	ticket, comment, replayed, err := h.addComment(id, in.Comment, resp, rd)
	return ResponseResult{Ticket: ticket, Comment: comment, Replayed: replayed, Transitioned: rd.transitioned}, err
}

// SelfFeedbackProject is the dedicated siding slug used for Flapboard self-feedback.
const SelfFeedbackProject = "flapboard-feedback"

// SelfFeedbackRepo is the upstream GitHub repository targeted by Flapboard self-feedback.
const SelfFeedbackRepo = "mschulkind-oss/flapboard"

var (
	// ErrUpstreamDisabled is returned when github_upstream.enabled is false.
	ErrUpstreamDisabled = errors.New("github_upstream is not enabled")
	// ErrUpstreamConflict is returned when a ticket already has an external_ref or an upstream is in flight.
	ErrUpstreamConflict = errors.New("ticket already has an external_ref")
	// ErrUpstreamNotEligible is returned when a ticket is not on an external/siding board or self-feedback is disabled.
	ErrUpstreamNotEligible = errors.New("ticket is not eligible for upstreaming")
)

var upstreamRepoRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// IssueResult holds the created external issue number, URL, and canonical external key.
type IssueResult struct {
	Number int
	URL    string
	Key    string
}

// IssueCreator creates an outbound issue on an external tracker (e.g. GitHub).
type IssueCreator interface {
	CreateIssue(ctx context.Context, repo, title, body string) (IssueResult, error)
}

// CreateIssueFunc adapts a function to IssueCreator.
type CreateIssueFunc func(ctx context.Context, repo, title, body string) (IssueResult, error)

// CreateIssue implements IssueCreator.
func (f CreateIssueFunc) CreateIssue(ctx context.Context, repo, title, body string) (IssueResult, error) {
	return f(ctx, repo, title, body)
}

// IssueCloser closes an issue on an external tracker (e.g. GitHub).
type IssueCloser interface {
	CloseIssue(ctx context.Context, repo string, issueNumber int) error
}

// CloseIssueFunc adapts a function to IssueCloser.
type CloseIssueFunc func(ctx context.Context, repo string, issueNumber int) error

// CloseIssue implements IssueCloser.
func (f CloseIssueFunc) CloseIssue(ctx context.Context, repo string, issueNumber int) error {
	return f(ctx, repo, issueNumber)
}

// UpstreamTicketInput holds parameters for human-approved upstream GitHub issue creation.
type UpstreamTicketInput struct {
	Repo         string
	Title        string
	Body         string
	ApprovedBy   string
	ScopeProject string
}

// ExternalPublishResult holds the external ID and permalink returned by an outbound comment publisher.
type ExternalPublishResult struct {
	ExternalID  string
	ExternalURL string
}

// CommentPublisher publishes an approved outbound comment to an external tracker (e.g. GitHub).
type CommentPublisher interface {
	PublishComment(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error)
}

// PublishCommentFunc adapts a function to CommentPublisher.
type PublishCommentFunc func(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error)

// PublishComment implements CommentPublisher.
func (f PublishCommentFunc) PublishComment(ctx context.Context, ref model.ExternalRef, body string) (ExternalPublishResult, error) {
	return f(ctx, ref, body)
}

// CreateTicketInput holds parameters for filing a new ticket.
type CreateTicketInput struct {
	Project         string
	BoardType       string // optional: e.g. "external" for auto-created external feedback boards
	Repo            string // optional: upstream repo/URL when auto-creating an external board
	Kind            string
	Title           string
	Slug            string
	Body            string
	Priority        string
	HumanRank       *int64 // optional Needs You rank; nil leaves the ticket unranked
	Severity        string
	Labels          []string
	Topics          []string
	Targets         []string // explicit survey/feedback target project slugs
	TargetTopics    []string // expand targets to all adopted managed projects subscribed to any of these topics
	TargetAll       bool     // expand targets to all adopted managed Concourse projects (excluding sender)
	ExcludedTargets []string // target project slugs marked non-blocking/skipped
	FollowUpOf      string   // optional parent survey ID
	Draft           bool     // when true, suppress attention and hide from Active surveys
	DependsOn       []string // canonical or slugged blocker ticket IDs
	WatchOn         []string // states the filing actor subscribes to (rule state)
	UnwatchOn       []string // states the filing actor unsubscribes from (rule state)
	Context         map[string]string
	Actor           string
	Provenance      string
	Trust           string
	IdempotencyKey  string
	ScopeProject    string
	ScopeProjects   []string // optional authorized projects for roadmap writes
	Principal       string   // recording principal ID, never taken from Actor
}

// UpdateTicketInput holds partial update fields for a ticket.
type UpdateTicketInput struct {
	Status   *string
	Priority *string
	// HumanRank sets the Needs You rank (0 and negatives are valid). ClearHumanRank removes it.
	// Both zero values mean the rank is left unchanged.
	HumanRank             *int64
	ClearHumanRank        bool
	Severity              *string
	Title                 *string
	Slug                  *string
	Body                  *string
	AddLabels             []string
	RemoveLabels          []string
	AddTopics             []string
	RemoveTopics          []string
	AddWatchers           []string
	RemoveWatchers        []string
	WatchOn               []string // states the actor subscribes to (rule state); never edits watchers
	UnwatchOn             []string // states the actor unsubscribes from (rule state)
	AddDependsOn          []string
	RemoveDependsOn       []string
	Principal             string // recording principal ID, never taken from Actor
	Draft                 *bool
	AddExcludedTargets    []string
	RemoveExcludedTargets []string
	FollowUpOf            *string
	Reping                bool
	RepingTargets         []string
	Actor                 string
	ScopeProject          string
}

// AddCommentInput holds parameters for appending a comment (optionally replying to a parent comment).
type AddCommentInput struct {
	Body           string
	ParentID       string
	To             []string
	NoWatch        bool
	Visibility     string // "" or "internal" (default), or "public" (GitHub-sourced tickets only)
	CloseIssue     bool   // when true, propose closing the linked GitHub issue upon approval
	Actor          string
	Provenance     string
	Trust          string
	IdempotencyKey string
	ScopeProject   string
	// Revision is the raw revision token of a revision-bound reply (POST .../comment-revision).
	// Empty for an ordinary reply. See docs/design/revision-bound-attention-ack.md §3.2 and §4.4.
	Revision string
}

// ErrIdempotencyConflict reports an Idempotency-Key already recorded for a different write.
// Revision-bound replies return it for any hit that does not replay the same protected comment.
var ErrIdempotencyConflict = errors.New("idempotency key was already used for a different write")

// ApproveOutboxCommentInput holds parameters for approving (and optionally editing) an outbox comment.
type ApproveOutboxCommentInput struct {
	Body               *string // optional edited Markdown body; nil keeps existing body
	Actor              string  // defaults to "human" when empty
	CloseIssue         bool    // when true, also close the linked GitHub issue after publishing
	CloseIssueOverride *bool   // when non-nil, explicitly overrides comment.CloseIssue (e.g. Edit & Post)
	ScopeProject       string
}

// RejectOutboxCommentInput holds parameters for rejecting an outbox comment (converting it to internal).
type RejectOutboxCommentInput struct {
	Actor        string // defaults to "human" when empty
	ScopeProject string
}

// ResolveCommentInput holds parameters for resolving or reopening a comment branch.
type ResolveCommentInput struct {
	Resolved     bool
	Actor        string
	ScopeProject string
}

// EditCommentInput holds parameters for editing an existing comment's body in place.
type EditCommentInput struct {
	Body         string
	CloseIssue   *bool
	Actor        string
	ScopeProject string
}

// AdoptProjectInput holds parameters for adopting a new project on the hub.
type AdoptProjectInput struct {
	Slug           string
	Type           string // optional board type (default "managed")
	DisplayName    string
	Description    string
	IDPrefix       string
	Kinds          []string
	Repo           string
	Keywords       []string
	Topics         []string
	Metadata       map[string]string
	FromInboxQuery string
	Actor          string
}

// UpdateProjectInput holds partial metadata updates for an adopted project.
type UpdateProjectInput struct {
	Type           *string
	DisplayName    *string
	Description    *string
	Repo           *string
	Kinds          []string
	AddKeywords    []string
	RemoveKeywords []string
	AddTopics      []string
	RemoveTopics   []string
	SetMetadata    map[string]string
	RemoveMetadata []string
	Actor          string
	ScopeProject   string
}

// MoveTicketInput holds parameters for moving a ticket to another adopted project.
type MoveTicketInput struct {
	TargetProject string
	Actor         string
	ScopeProject  string
}

// Hub coordinates canonical Markdown storage, ephemeral SQLite indexing, and live pub/sub.
type Hub struct {
	// responseMu serializes response writes so canonical order matches event order.
	responseMu sync.Mutex
	cfgMu      sync.RWMutex
	// clockMu guards clock. A nil clock means the wall clock.
	clockMu sync.RWMutex
	clock   func() time.Time
	cfg     *config.Config
	store   *store.MarkdownStore
	index   *index.Index
	bus     *pubsub.PubSub[string, []model.Event]
	// tw tracks live ticket-scoped (secondary) watchers; it has its own lock, independent of busMu.
	tw *ticketWatchRegistry
	// def tracks in-process expiry timers for ephemeral revision-scoped attention deferrals.
	def *deferralRegistry
	// roadmapBatch is set only while a composite update holds roadmapMu and its
	// index event batch; read and written only under roadmapMu.
	roadmapBatch *index.EventBatch
	busMu        sync.RWMutex
	// docsMu serializes SyncDocs so concurrent snapshots cannot interleave their doc writes.
	docsMu sync.Mutex
	// mergeMu serializes MergeTicket so the cycle checks and writes are atomic against concurrent merges.
	mergeMu         sync.Mutex
	closed          bool
	pubMu           sync.RWMutex
	publisher       CommentPublisher
	issueCreator    IssueCreator
	issueCloser     IssueCloser
	prMutator       PRMutator
	bridgeTransport BridgeTransport
	outboxMu        sync.Mutex
	outboxInFlight  map[string]bool
	roadmapMu       sync.Mutex
	// judgmentMu serializes judgment canonical commits with their SQLite projections.
	judgmentMu sync.Mutex
	// publicRoadmapMu guards the public roadmap fetcher and per-project ETag cache.
	publicRoadmapMu      sync.Mutex
	publicRoadmapFetcher PublicRoadmapFetcher
	publicRoadmapCache   map[string]publicRoadmapCacheEntry
	// publicRoadmapFlights coalesces concurrent RetrievePublicRoadmap calls per project.
	publicRoadmapFlights map[string]*publicRoadmapFlight
}

// SetCommentPublisher configures the outbound external comment publisher (e.g. GitHub `gh`).
func (h *Hub) SetCommentPublisher(p CommentPublisher) {
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	h.publisher = p
}

func (h *Hub) commentPublisher() CommentPublisher {
	h.pubMu.RLock()
	defer h.pubMu.RUnlock()
	return h.publisher
}

// SetIssueCreator configures the outbound external issue creator (e.g. GitHub `gh`).
func (h *Hub) SetIssueCreator(c IssueCreator) {
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	h.issueCreator = c
}

func (h *Hub) issueCreatorOrNil() IssueCreator {
	h.pubMu.RLock()
	defer h.pubMu.RUnlock()
	return h.issueCreator
}

// SetIssueCloser configures the outbound external issue closer (e.g. GitHub `gh`).
func (h *Hub) SetIssueCloser(c IssueCloser) {
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	h.issueCloser = c
}

func (h *Hub) issueCloserOrNil() IssueCloser {
	h.pubMu.RLock()
	defer h.pubMu.RUnlock()
	return h.issueCloser
}

// SetPRMutator configures the outbound GitHub PR mutator.
func (h *Hub) SetPRMutator(m PRMutator) {
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	h.prMutator = m
}

// SetBridgeTransport configures the outbound transport used by bridge sync. A nil
// transport falls back to HTTPBridgeTransport.
func (h *Hub) SetBridgeTransport(t BridgeTransport) {
	h.pubMu.Lock()
	defer h.pubMu.Unlock()
	h.bridgeTransport = t
}

func (h *Hub) bridgeTransportOrDefault() BridgeTransport {
	h.pubMu.RLock()
	defer h.pubMu.RUnlock()
	if h.bridgeTransport != nil {
		return h.bridgeTransport
	}
	return &HTTPBridgeTransport{}
}

func (h *Hub) prMutatorOrNil() PRMutator {
	h.pubMu.RLock()
	defer h.pubMu.RUnlock()
	return h.prMutator
}

func (h *Hub) tryAcquireOutboxLock(key string) bool {
	h.outboxMu.Lock()
	defer h.outboxMu.Unlock()
	if h.outboxInFlight == nil {
		h.outboxInFlight = make(map[string]bool)
	}
	if h.outboxInFlight[key] {
		return false
	}
	h.outboxInFlight[key] = true
	return true
}

func (h *Hub) releaseOutboxLock(key string) {
	h.outboxMu.Lock()
	delete(h.outboxInFlight, key)
	h.outboxMu.Unlock()
}

// New creates a Hub and automatically populates an empty SQLite index from canonical Markdown files.
// SetClock replaces the hub's clock, which stamps revision classification (the ack and reply
// paths compare a token's read_at against it). A nil fn restores the wall clock. It exists so
// tests can set the clock back without sleeping.
func (h *Hub) SetClock(fn func() time.Time) {
	h.clockMu.Lock()
	defer h.clockMu.Unlock()
	h.clock = fn
}

// now returns the hub's current time in UTC.
func (h *Hub) now() time.Time {
	h.clockMu.RLock()
	fn := h.clock
	h.clockMu.RUnlock()
	if fn != nil {
		return fn().UTC()
	}
	return time.Now().UTC()
}

func New(cfg *config.Config, st *store.MarkdownStore, idx *index.Index) (*Hub, error) {
	h := &Hub{
		cfg:   cfg,
		store: st,
		index: idx,
		bus:   pubsub.New[string, []model.Event](64),
		tw:    newTicketWatchRegistry(),
		def:   newDeferralRegistry(),
	}
	idx.SetEventPublisher(h.publish)

	count, err := idx.TicketCount()
	if err != nil {
		return nil, err
	}
	projects, err := st.ListProjects()
	if err != nil {
		return nil, fmt.Errorf("initial project scan: %w", err)
	}
	if count == 0 {
		bundles, err := st.LoadAll()
		if err != nil {
			return nil, fmt.Errorf("initial store scan: %w", err)
		}
		if len(bundles) > 0 || len(projects) > 0 {
			if _, _, err := h.Reindex(); err != nil {
				return nil, fmt.Errorf("initial reindex: %w", err)
			}
		}
	} else {
		for _, p := range projects {
			if err := idx.UpsertProject(p); err != nil {
				return nil, fmt.Errorf("sync project %s: %w", p.Slug, err)
			}
		}
	}
	if _, err := h.PromoteQuarantinedTrustedTickets("", "hub:startup"); err != nil {
		return nil, fmt.Errorf("promote quarantined trusted tickets: %w", err)
	}
	if err := h.rehydrateDeferrals(); err != nil {
		return nil, fmt.Errorf("rehydrate attention deferrals: %w", err)
	}
	return h, nil
}

// ErrHubClosed is returned when a subscription is requested after Close.
var ErrHubClosed = errors.New("hub is closed")

// unsubBus removes rawCh from the event topic unless the hub is closed. The read lock keeps Close from
// shutting the broker down between the closed check and the Unsub.
func (h *Hub) unsubBus(rawCh chan []model.Event) {
	h.busMu.RLock()
	defer h.busMu.RUnlock()
	if !h.closed {
		h.bus.Unsub(rawCh, eventTopic)
	}
}

// publish delivers evs to bus subscribers as one group. Indexed events reach it
// through the Index post-commit publisher, which runs under the index event lock so
// publication order matches events.seq order.
func (h *Hub) publish(evs ...model.Event) {
	if len(evs) == 0 {
		return
	}
	h.busMu.RLock()
	defer h.busMu.RUnlock()
	if h.closed {
		return
	}
	h.bus.TryPub(append([]model.Event(nil), evs...), eventTopic)
}

// Close shuts down the pub/sub broker and SQLite index.
func (h *Hub) Close() error {
	h.busMu.Lock()
	alreadyClosed := h.closed
	h.closed = true
	h.busMu.Unlock()
	if !alreadyClosed {
		h.def.shutdown()
		h.tw.shutdown()
		h.bus.Shutdown()
	}
	return h.index.Close()
}

// Config returns the active hub config.
func (h *Hub) Config() *config.Config {
	h.cfgMu.RLock()
	defer h.cfgMu.RUnlock()
	return h.cfg
}

// SetConfig replaces the active hub config in memory.
func (h *Hub) SetConfig(cfg *config.Config) {
	h.cfgMu.Lock()
	defer h.cfgMu.Unlock()
	h.cfg = cfg
}

// Store returns the canonical Markdown store.
func (h *Hub) Store() *store.MarkdownStore { return h.store }

// Index returns the SQLite index.
func (h *Hub) Index() *index.Index { return h.index }

// Epoch returns the current SQLite epoch UUID.
func (h *Hub) Epoch() string { return h.index.Epoch() }

// HeadSeq returns the latest event sequence number.
func (h *Hub) HeadSeq() (int64, error) { return h.index.HeadSeq() }

// CreateTicket validates, persists to Markdown first, updates SQLite + FTS5, and publishes an event.
// Returns (ticket, replayedFromIdempotency, err).
func (h *Hub) CreateTicket(in CreateTicketInput) (model.Ticket, bool, error) {
	return h.createTicket(in, nil)
}

// createTicket is the shared body of CreateTicket and FileRequest. A non-nil req
// is written as the ticket's request record.
func (h *Hub) createTicket(in CreateTicketInput, req *model.HumanRequest) (model.Ticket, bool, error) {
	if strings.TrimSpace(in.Actor) == "" {
		return model.Ticket{}, false, fmt.Errorf("actor is required")
	}
	if strings.TrimSpace(in.Title) == "" {
		return model.Ticket{}, false, fmt.Errorf("title is required")
	}
	if len(in.Body) > model.MaxBodyBytes {
		return model.Ticket{}, false, fmt.Errorf("ticket body exceeds %d bytes", model.MaxBodyBytes)
	}
	boardType := strings.ToLower(strings.TrimSpace(in.BoardType))
	if boardType != "" {
		bt, ok := model.LookupBoardType(boardType)
		if !ok {
			return model.Ticket{}, false, fmt.Errorf("invalid board type %q", in.BoardType)
		}
		if strings.TrimSpace(in.Project) == "" || strings.EqualFold(strings.TrimSpace(in.Project), model.InboxProject) {
			return model.Ticket{}, false, fmt.Errorf("source/project slug is required when using board type %q", bt.Name)
		}
		if err := h.Config().ValidateProject(in.Project); err != nil {
			return model.Ticket{}, false, err
		}
		existingProj, gerr := h.store.GetProject(in.Project)
		if gerr == nil {
			if existingProj.EffectiveType() != bt.Name {
				return model.Ticket{}, false, fmt.Errorf("project %q is a %s board; file directly with --project %s instead", existingProj.Slug, existingProj.EffectiveType(), existingProj.Slug)
			}
		} else if (errors.Is(gerr, store.ErrNotFound) || errors.Is(gerr, store.ErrProjectNotAdopted)) && bt.AutoCreate {
			if _, _, aerr := h.AdoptProject(AdoptProjectInput{
				Slug:  in.Project,
				Type:  bt.Name,
				Repo:  strings.TrimSpace(in.Repo),
				Actor: in.Actor,
			}); aerr != nil && !errors.Is(aerr, store.ErrProjectExists) {
				return model.Ticket{}, false, aerr
			}
		} else {
			return model.Ticket{}, false, gerr
		}
	} else {
		if strings.TrimSpace(in.Project) == "" {
			in.Project = model.InboxProject
		}
		if err := h.Config().ValidateProject(in.Project); err != nil {
			return model.Ticket{}, false, err
		}
	}
	proj, err := h.store.GetProject(in.Project)
	if err != nil {
		return model.Ticket{}, false, err
	}
	if proj.EffectiveType() == model.BoardTypeExternal && strings.TrimSpace(proj.Repo) == "" {
		if repo := strings.TrimSpace(in.Repo); repo != "" {
			updatedProj, uerr := h.UpdateProject(proj.Slug, UpdateProjectInput{
				Repo:  &repo,
				Actor: in.Actor,
			})
			if uerr != nil {
				return model.Ticket{}, false, uerr
			}
			proj = updatedProj
		}
	}
	allowedKinds := h.allowedKindsFor(proj)
	if in.Kind == "" {
		in.Kind = allowedKinds[0]
	}
	// Accept "feedback" as a friendly alias for "idea" when not explicitly configured as its own kind.
	if in.Kind == "feedback" && !slices.Contains(allowedKinds, "feedback") && slices.Contains(allowedKinds, "idea") {
		in.Kind = "idea"
	}
	if !slices.Contains(allowedKinds, in.Kind) {
		return model.Ticket{}, false, fmt.Errorf("invalid kind %q for project %q (allowed: %s)", in.Kind, in.Project, strings.Join(allowedKinds, ", "))
	}
	if in.Priority == "" {
		in.Priority = "normal"
	}
	if !model.IsValidPriority(in.Priority) {
		return model.Ticket{}, false, fmt.Errorf("invalid priority %q", in.Priority)
	}
	in.Severity = strings.ToLower(strings.TrimSpace(in.Severity))
	if !model.IsValidSeverity(in.Severity) {
		return model.Ticket{}, false, fmt.Errorf("invalid severity %q (allowed: %s)", in.Severity, strings.Join(model.ValidSeverities, ", "))
	}

	if in.IdempotencyKey != "" {
		resType, resID, ok, err := h.index.LookupIdempotency(in.IdempotencyKey)
		if err != nil {
			return model.Ticket{}, false, err
		}
		if ok && resType == "ticket" {
			existing, _, err := h.index.GetTicket(resID)
			if err == nil {
				if (existing.Request != nil) != (req != nil) {
					return model.Ticket{}, false, idempotencyKindConflict(in.IdempotencyKey)
				}
				return existing, true, nil
			}
		}
	}

	watchers := []string{in.Actor}
	if mentions := model.ExtractProjectMentions(in.Title + "\n" + in.Body); len(mentions) > 0 {
		adoptedSet := make(map[string]bool)
		if projs, perr := h.store.ListProjects(); perr == nil {
			for _, p := range projs {
				adoptedSet[p.Slug] = true
			}
		}
		for _, m := range mentions {
			if adoptedSet[m] {
				watchers = append(watchers, "project:"+m)
			}
		}
	}

	normTopics, err := model.NormalizeTopics(in.Topics)
	if err != nil {
		return model.Ticket{}, false, err
	}
	resolvedTargets, err := h.resolveSurveyTargets(in.Targets, in.TargetTopics, in.TargetAll, in.Actor)
	if err != nil {
		return model.Ticket{}, false, err
	}
	addItems, err := h.resolveDependencyIDs("", in.Project, in.ScopeProject, in.ScopeProjects, in.Actor, in.DependsOn)
	if err != nil {
		return model.Ticket{}, false, err
	}
	excludedTargets := normalizeTargetSlugs(in.ExcludedTargets)
	followUpOf := h.normalizeFollowUpOf(in.FollowUpOf)
	status := "open"
	if len(resolvedTargets) > 0 {
		status = "in_progress"
	}
	tmpl := model.Ticket{
		Project:          in.Project,
		Kind:             in.Kind,
		Title:            strings.TrimSpace(in.Title),
		Slug:             strings.TrimSpace(in.Slug),
		Body:             in.Body,
		Status:           status,
		Priority:         in.Priority,
		ProposedPriority: in.Priority,
		Severity:         in.Severity,
		ProposedSeverity: in.Severity,
		Labels:           dedupeStrings(in.Labels),
		Topics:           normTopics,
		Targets:          resolvedTargets,
		ExcludedTargets:  excludedTargets,
		FollowUpOf:       followUpOf,
		Draft:            in.Draft,
		Reporter:         in.Actor,
		Provenance:       strings.TrimSpace(in.Provenance),
		Trust:            strings.TrimSpace(in.Trust),
		Watchers:         dedupeStrings(watchers),
		Context:          in.Context,
		Request:          req,
	}
	model.SetTicketHumanRank(&tmpl, copyHumanRank(in.HumanRank))
	prepare := func(boardType string, t *model.Ticket) error {
		_, err := applyWatchOnRules(t, boardType, in.Actor, in.WatchOn, in.UnwatchOn)
		return err
	}
	created, err := h.createWithDependencies(tmpl, prepare, strings.TrimSpace(in.Principal), in.Actor, addItems)
	if err != nil {
		return model.Ticket{}, false, err
	}

	eventWatchers := created.Watchers
	eventTopics := created.Topics
	eventTargets := activeEventTargets(created, proj.EffectiveType())
	if created.Draft {
		eventWatchers = nil
		eventTopics = nil
		eventTargets = nil
	}

	_, err = h.index.UpsertTicketAndEvent(created, model.Event{
		Type:      "ticket.created",
		Project:   created.Project,
		TicketID:  created.ID,
		DisplayID: created.DisplayID(),
		Status:    created.Status,
		Kind:      created.Kind,
		Actor:     in.Actor,
		Watchers:  eventWatchers,
		Topics:    eventTopics,
		Targets:   eventTargets,
		Payload: map[string]any{
			"title":    created.Title,
			"priority": created.Priority,
		},
	}, in.IdempotencyKey)
	if err != nil {
		return model.Ticket{}, false, fmt.Errorf("index ticket after disk write (run reindex): %w", err)
	}

	return created, false, nil
}

// resolveSurveyTargets expands explicit --to targets, --to-topic subscriptions,
// and --to-all (all adopted managed Concourse projects) into a deterministic,
// deduplicated list of adopted project slugs (excluding inbox and the sender's project).
func (h *Hub) resolveSurveyTargets(explicit, targetTopics []string, targetAll bool, actor string) ([]string, error) {
	if len(explicit) == 0 && len(targetTopics) == 0 && !targetAll {
		return nil, nil
	}
	projs, err := h.store.ListProjects()
	if err != nil {
		return nil, err
	}
	adopted := make(map[string]model.Project, len(projs))
	for _, p := range projs {
		adopted[p.Slug] = p
	}
	senderProj := model.CanonicalProject(actor)
	selected := make(map[string]bool)

	for _, raw := range explicit {
		for _, part := range strings.Split(raw, ",") {
			slug := strings.ToLower(strings.TrimSpace(part))
			if slug == "" {
				continue
			}
			if cp := model.CanonicalProject(slug); cp != "" {
				slug = cp
			}
			if _, ok := adopted[slug]; !ok {
				return nil, fmt.Errorf("target project %q is not adopted", slug)
			}
			if slug == model.InboxProject || slug == senderProj {
				continue
			}
			selected[slug] = true
		}
	}

	if len(targetTopics) > 0 {
		normTopics, err := model.NormalizeTopics(targetTopics)
		if err != nil {
			return nil, err
		}
		topicSet := make(map[string]bool, len(normTopics))
		for _, t := range normTopics {
			topicSet[t] = true
		}
		for _, p := range projs {
			if p.Slug == model.InboxProject || p.Slug == senderProj || p.EffectiveType() != model.BoardTypeManaged {
				continue
			}
			for _, pt := range p.Topics {
				if topicSet[pt] {
					selected[p.Slug] = true
					break
				}
			}
		}
	}

	if targetAll {
		for _, p := range projs {
			if p.Slug == model.InboxProject || p.Slug == senderProj || p.EffectiveType() != model.BoardTypeManaged {
				continue
			}
			selected[p.Slug] = true
		}
	}

	out := make([]string, 0, len(selected))
	for slug := range selected {
		out = append(out, slug)
	}
	slices.Sort(out)
	return out, nil
}

// activeEventTargets returns non-excluded targets for an active, non-draft,
// non-paused ticket so SSE subscribers watching --for <target> are only woken
// when a survey is live and the target is not excluded.
func activeEventTargets(t model.Ticket, btype string) []string {
	if t.Draft || t.Status == "paused" || model.IsTerminalStatusForType(btype, t.Status) || len(t.Targets) == 0 {
		return nil
	}
	if len(t.ExcludedTargets) == 0 {
		return slices.Clone(t.Targets)
	}
	excluded := make(map[string]bool, len(t.ExcludedTargets))
	for _, ex := range normalizeTargetSlugs(t.ExcludedTargets) {
		excluded[ex] = true
	}
	var out []string
	for _, target := range t.Targets {
		if !excluded[target] {
			out = append(out, target)
		}
	}
	return out
}

// normalizeTargetSlugs trims, lowercases, resolves "project:<slug>/..." actors,
// deduplicates, and sorts target project slugs.
func normalizeTargetSlugs(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(raw))
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			slug := strings.ToLower(strings.TrimSpace(part))
			if slug == "" {
				continue
			}
			if cp := model.CanonicalProject(slug); cp != "" {
				slug = cp
			}
			if !seen[slug] {
				seen[slug] = true
				out = append(out, slug)
			}
		}
	}
	slices.Sort(out)
	return out
}

func (h *Hub) normalizeFollowUpOf(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if tk, _, err := h.index.GetTicket(trimmed); err == nil {
		return tk.ID
	}
	if canonical, _, _, err := model.ParseTicketID(trimmed); err == nil {
		return canonical
	}
	return trimmed
}

// UpdateTicket mutates canonical Markdown first, updates SQLite + FTS5, and publishes an event.
func (h *Hub) UpdateTicket(id string, in UpdateTicketInput) (model.Ticket, error) {
	return h.updateTicket(id, in, nil)
}

// updateTicket is the shared body of UpdateTicket and the composite update. With a
// non-nil cs it indexes through the composite's event batch (tagging the batch pair)
// and defers post-publish work to cs.after.
func (h *Hub) updateTicket(id string, in UpdateTicketInput, cs *compositeUpdate) (model.Ticket, error) {
	if strings.TrimSpace(in.Actor) == "" {
		return model.Ticket{}, fmt.Errorf("actor is required")
	}
	if in.Body != nil && len(*in.Body) > model.MaxBodyBytes {
		return model.Ticket{}, fmt.Errorf("ticket body exceeds %d bytes", model.MaxBodyBytes)
	}
	if _, err := model.NormalizeTopics(in.AddTopics); err != nil {
		return model.Ticket{}, err
	}
	if _, err := model.NormalizeTopics(in.RemoveTopics); err != nil {
		return model.Ticket{}, err
	}
	if in.Priority != nil && !model.IsValidPriority(*in.Priority) {
		return model.Ticket{}, fmt.Errorf("invalid priority %q", *in.Priority)
	}
	if in.Severity != nil {
		s := strings.ToLower(strings.TrimSpace(*in.Severity))
		if !model.IsValidSeverity(s) {
			return model.Ticket{}, fmt.Errorf("invalid severity %q (allowed: %s)", *in.Severity, strings.Join(model.ValidSeverities, ", "))
		}
		in.Severity = &s
	}

	existing, _, err := h.GetTicket(id, in.ScopeProject)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) && (len(in.AddWatchers) > 0 || len(in.AddDependsOn) > 0) {
			if rmProj, rmEntry, rerr := h.index.FindRoadmapEntry(in.ScopeProject, id); rerr == nil {
				if in.ScopeProject != "" && in.ScopeProject != rmProj {
					return model.Ticket{}, store.ErrNotFound
				}
				if in.Status != nil {
					proj, err := h.store.GetProject(rmProj)
					if err != nil {
						return model.Ticket{}, err
					}
					if !model.IsValidStatusForType(proj.EffectiveType(), *in.Status) {
						return model.Ticket{}, fmt.Errorf("invalid status %q", *in.Status)
					}
				}
				// Validate all blockers (including the target's own repo key) before
				// creating or announcing the target ticket.
				if _, err := h.planDependencies(rmProj+":"+rmEntry.RepoKey, rmProj, in.ScopeProject, nil, in.AddDependsOn); err != nil {
					return model.Ticket{}, err
				}
				matTk, _, merr := h.materializeRoadmapEntryFor(cs, MaterializeRoadmapInput{
					Project: rmProj,
					RepoKey: rmEntry.RepoKey,
					Actor:   in.Actor,
				})
				if merr != nil {
					return model.Ticket{}, merr
				}
				existing, _, err = h.GetTicket(matTk.ID, in.ScopeProject)
			}
		}
		if err != nil {
			return model.Ticket{}, err
		}
	}
	btype := model.BoardTypeManaged
	if proj, perr := h.store.GetProject(existing.Project); perr == nil {
		btype = proj.EffectiveType()
	}
	if in.Status != nil {
		if !model.IsValidStatusForType(btype, *in.Status) {
			bt, _ := model.LookupBoardType(btype)
			return model.Ticket{}, fmt.Errorf("invalid status %q for %s board (allowed: %s)", *in.Status, btype, strings.Join(bt.Statuses, ", "))
		}
	}
	var addItems []preparedDependency
	addTokens := splitDependencyTokens(in.AddDependsOn)
	removeTokens := splitDependencyTokens(in.RemoveDependsOn)
	if len(addTokens) > 0 {
		var derr error
		addItems, derr = h.resolveDependencyIDsFor(cs, existing.ID, existing.Project, in.ScopeProject, nil, in.Actor, in.AddDependsOn)
		if derr != nil {
			return model.Ticket{}, derr
		}
	}

	oldStatus := existing.Status
	oldReq := existing.Request
	oldDraft := existing.Draft
	// ruleOnly is a request whose only effect is subscription state; an unchanged one writes nothing.
	ruleOnly := (len(in.WatchOn) > 0 || len(in.UnwatchOn) > 0) &&
		in.Status == nil && in.Priority == nil && in.HumanRank == nil && !in.ClearHumanRank && in.Severity == nil && in.Title == nil &&
		in.Slug == nil && in.Body == nil && in.Draft == nil && in.FollowUpOf == nil &&
		!in.Reping && len(in.RepingTargets) == 0 &&
		len(in.AddLabels) == 0 && len(in.RemoveLabels) == 0 &&
		len(in.AddTopics) == 0 && len(in.RemoveTopics) == 0 &&
		len(in.AddExcludedTargets) == 0 && len(in.RemoveExcludedTargets) == 0 &&
		len(in.AddDependsOn) == 0 && len(in.RemoveDependsOn) == 0 &&
		len(in.AddWatchers) == 0 && len(in.RemoveWatchers) == 0

	mutate := func(t *model.Ticket, boardType string) error {
		if in.Status != nil {
			if *in.Status == "resolved" && t.Request != nil && !model.RequestFulfilled(t.Request.Type, t.Request.LatestOutcome) {
				if t.Request.LatestOutcome == "" {
					return fmt.Errorf("%w: no response is recorded yet; record a fulfilling response first", ErrRequestUnfulfilled)
				}
				return fmt.Errorf("%w: latest outcome is %q; record a fulfilling response first", ErrRequestUnfulfilled, t.Request.LatestOutcome)
			}
			t.Status = *in.Status
		}
		if in.Priority != nil {
			t.Priority = *in.Priority
		}
		if in.ClearHumanRank {
			model.SetTicketHumanRank(t, nil)
		} else if in.HumanRank != nil {
			model.SetTicketHumanRank(t, copyHumanRank(in.HumanRank))
		}
		if in.Severity != nil {
			t.Severity = *in.Severity
		}
		if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
			t.Title = strings.TrimSpace(*in.Title)
		}
		if in.Slug != nil && strings.TrimSpace(*in.Slug) != "" {
			t.Slug = strings.TrimSpace(*in.Slug)
		}
		if in.Body != nil {
			t.Body = *in.Body
		}
		if len(in.AddLabels) > 0 {
			t.Labels = dedupeStrings(append(t.Labels, in.AddLabels...))
		}
		if len(in.RemoveLabels) > 0 {
			var filtered []string
			for _, l := range t.Labels {
				if !slices.Contains(in.RemoveLabels, l) {
					filtered = append(filtered, l)
				}
			}
			t.Labels = filtered
		}
		if len(in.AddTopics) > 0 {
			addT, err := model.NormalizeTopics(in.AddTopics)
			if err != nil {
				return err
			}
			t.Topics = dedupeStrings(append(t.Topics, addT...))
		}
		if len(in.RemoveTopics) > 0 {
			rmT, err := model.NormalizeTopics(in.RemoveTopics)
			if err != nil {
				return err
			}
			rm := map[string]bool{}
			for _, topic := range rmT {
				rm[topic] = true
			}
			var kept []string
			for _, topic := range t.Topics {
				if !rm[topic] {
					kept = append(kept, topic)
				}
			}
			t.Topics = kept
		}
		if len(in.AddWatchers) > 0 {
			t.Watchers = dedupeStrings(append(t.Watchers, in.AddWatchers...))
		}
		if len(in.RemoveWatchers) > 0 {
			rm := make([]string, 0, len(in.RemoveWatchers))
			for _, w := range in.RemoveWatchers {
				if trimmed := strings.TrimSpace(w); trimmed != "" {
					rm = append(rm, trimmed)
				}
			}
			var filtered []string
			for _, w := range t.Watchers {
				if !slices.Contains(rm, w) {
					filtered = append(filtered, w)
				}
			}
			t.Watchers = filtered
		}
		ruleChanged, err := applyWatchOnRules(t, boardType, in.Actor, in.WatchOn, in.UnwatchOn)
		if err != nil {
			return err
		}
		if ruleOnly && !ruleChanged {
			return store.ErrNoWrite
		}
		if in.Draft != nil {
			t.Draft = *in.Draft
		}
		if in.FollowUpOf != nil {
			t.FollowUpOf = h.normalizeFollowUpOf(*in.FollowUpOf)
		}
		if len(in.AddExcludedTargets) > 0 {
			t.ExcludedTargets = normalizeTargetSlugs(append(t.ExcludedTargets, in.AddExcludedTargets...))
		}
		if len(in.RemoveExcludedTargets) > 0 {
			rmEx := normalizeTargetSlugs(in.RemoveExcludedTargets)
			var filtered []string
			for _, ex := range normalizeTargetSlugs(t.ExcludedTargets) {
				if !slices.Contains(rmEx, ex) {
					filtered = append(filtered, ex)
				}
			}
			t.ExcludedTargets = filtered
		}
		if in.Reping || len(in.RepingTargets) > 0 {
			now := time.Now().UTC()
			if in.Reping {
				t.SurveyPingedAt = &now
			}
			if repingTargets := normalizeTargetSlugs(in.RepingTargets); len(repingTargets) > 0 {
				if t.TargetPingedAt == nil {
					t.TargetPingedAt = make(map[string]time.Time, len(repingTargets))
				}
				for _, slug := range repingTargets {
					t.TargetPingedAt[slug] = now
				}
			}
		}
		return nil
	}
	var updated model.Ticket
	if len(addTokens) == 0 && len(removeTokens) == 0 {
		updated, err = h.store.UpdateTicketBoard(existing.ID, func(t *model.Ticket, boardType string) error {
			if merr := mutate(t, boardType); merr != nil {
				return merr
			}
			t.DependencyDeclarations = model.PruneDependencyDeclarations(t.DependsOn, t.DependencyDeclarations)
			return nil
		})
	} else {
		principal := strings.TrimSpace(in.Principal)
		updated, err = h.store.UpdateTicketCheckedBoard(existing.ID, func(g *store.DependencyGraph, t *model.Ticket, boardType string) error {
			if merr := mutate(t, boardType); merr != nil {
				return merr
			}
			return applyDependencyEdits(g, t, addItems, removeTokens, principal, in.Actor)
		})
	}
	if errors.Is(err, store.ErrNoWrite) {
		// A rule-only request that changes no subscription: nothing is written and no event is emitted.
		return updated, nil
	}
	if err != nil {
		return model.Ticket{}, err
	}

	watchersOnly := in.Status == nil &&
		in.Priority == nil &&
		in.HumanRank == nil &&
		!in.ClearHumanRank &&
		in.Severity == nil &&
		in.Title == nil &&
		in.Slug == nil &&
		in.Body == nil &&
		in.Draft == nil &&
		len(in.WatchOn) == 0 &&
		len(in.UnwatchOn) == 0 &&
		in.FollowUpOf == nil &&
		!in.Reping &&
		len(in.RepingTargets) == 0 &&
		len(in.AddLabels) == 0 &&
		len(in.RemoveLabels) == 0 &&
		len(in.AddTopics) == 0 &&
		len(in.RemoveTopics) == 0 &&
		len(in.AddExcludedTargets) == 0 &&
		len(in.RemoveExcludedTargets) == 0 &&
		len(in.AddDependsOn) == 0 &&
		len(in.RemoveDependsOn) == 0 &&
		(len(in.AddWatchers) > 0 || len(in.RemoveWatchers) > 0)

	evType := "ticket.updated"
	payload := map[string]any{"title": updated.Title}
	if updated.Status == oldStatus && !watchersOnly && !updated.Draft {
		payload[index.DutyProjectsKey] = h.dutyProjectsForMetadata(updated)
	}

	if updated.Status != oldStatus {
		evType = "ticket.status_changed"
		payload["from"] = oldStatus
		payload["to"] = updated.Status
		h.enrichStatusChangePayload(payload, updated, oldStatus, oldReq)
	} else if watchersOnly {
		evType = "ticket.watchers_changed"
	}

	eventWatchers := updated.Watchers
	eventTopics := updated.Topics
	var eventTargets, explicitWake, removedWake, lifecycleWake []string
	if updated.Draft || updated.Status == "paused" {
		eventWatchers = nil
		eventTopics = nil
	} else if !model.IsTerminalStatusForType(btype, updated.Status) {
		active := activeEventTargets(updated, btype)
		if in.Reping {
			eventTargets = active
			explicitWake = active
		} else {
			var wake []string
			if (oldDraft && !updated.Draft) || (oldStatus == "paused" && updated.Status != "paused") {
				if _, comments, gerr := h.index.GetTicket(updated.ID); gerr == nil {
					if ss := model.ComputeSurveyStatus(updated, comments); ss != nil {
						wake = append(wake, ss.Pending...)
					}
				} else {
					wake = append(wake, active...)
				}
				lifecycleWake = append([]string(nil), wake...)
			}
			for _, s := range normalizeTargetSlugs(in.RepingTargets) {
				if slices.Contains(active, s) && !slices.Contains(wake, s) {
					wake = append(wake, s)
				}
			}
			explicitWake = append([]string(nil), wake...)
			for _, s := range normalizeTargetSlugs(in.RemoveExcludedTargets) {
				if slices.Contains(active, s) && !slices.Contains(wake, s) {
					wake = append(wake, s)
					removedWake = append(removedWake, s)
				}
			}
			eventTargets = wake
		}
	}
	// Explicit wakes are snapshotted into the duty list. On a status change every explicit wake (survey
	// publish/resume, reping, removed excluded targets) is a deliberate lifecycle wake. On a metadata-only
	// ticket.updated only the survey publish/resume wake is: a reping, reping targets, or an excluded-target
	// removal combined with a priority/label edit must not widen that update's duty list, which reaches
	// project duty only through a matching metadata:true rule (D-AL3/D-AL4). Plain active targets are never
	// snapshotted: they must not widen an informational stage (D-AL3).
	var snapshotWake []string
	if evType == "ticket.status_changed" {
		snapshotWake = append(append([]string(nil), explicitWake...), removedWake...)
	} else {
		snapshotWake = lifecycleWake
	}
	if len(snapshotWake) > 0 && !updated.Draft && updated.Status != "paused" {
		duty, _ := payload[index.DutyProjectsKey].([]string)
		for _, tgt := range snapshotWake {
			if !slices.Contains(duty, tgt) {
				duty = append(duty, tgt)
			}
		}
		slices.Sort(duty)
		payload[index.DutyProjectsKey] = duty
	}

	evTmpl := model.Event{
		Type:      evType,
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     in.Actor,
		Watchers:  eventWatchers,
		Topics:    eventTopics,
		Targets:   eventTargets,
		Payload:   payload,
	}
	if cs != nil {
		err = cs.commitUpdate(updated, evTmpl)
	} else {
		_, err = h.index.UpsertTicketAndEvent(updated, evTmpl, "")
	}
	if err != nil {
		return model.Ticket{}, fmt.Errorf("index update after disk write (run reindex): %w", err)
	}
	if cs == nil && evType != "ticket.watchers_changed" {
		h.def.cancelTicket(updated.ID)
	}

	// When a blocker ticket transitions to a terminal status, wake downstream dependent
	// tickets' owning projects without requiring them to watch the blocker's noisy thread.
	if updated.Status != oldStatus {
		notify := func() {
			h.notifyDependentsFulfillmentChanged(updated, model.StatusFulfillment(oldStatus, oldReq), model.DependencyFulfillment(updated), in.Actor)
		}
		if cs != nil {
			cs.after = notify
		} else {
			notify()
		}
	}

	return updated, nil
}

// DependencySummaries returns resolved upstream blockers and downstream dependents for ticketID.
func (h *Hub) DependencySummaries(ticketID string) ([]model.DependencyRef, []model.DependencyRef, error) {
	return h.index.DependencySummaries(ticketID)
}

type plannedDependency struct {
	raw          string
	project, key string
}

// preparedDependency is a validated dependency token; lookup is what the locked graph resolves.
type preparedDependency struct {
	raw, lookup string
}

// planDependencies resolves and validates the entire list without creating tickets.
// selfID may also be a qualified repo key for an unmaterialized update target.
func (h *Hub) planDependencies(selfID, defaultProject, scopeProject string, scopeProjects []string, raw []string) ([]plannedDependency, error) {
	var pending []plannedDependency
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			targetID, status, _, err := h.store.ResolveDependencyRef(part)
			if err != nil {
				return nil, err
			}
			switch status {
			case model.ResolutionAmbiguous:
				return nil, fmt.Errorf("dependency ticket %q not found", part)
			case model.ResolutionResolved:
				if selfID != "" && targetID == selfID {
					return nil, fmt.Errorf("ticket %s cannot depend on itself", selfID)
				}
				pending = append(pending, plannedDependency{raw: part})
				continue
			}
			rmProj, rmEntry, rerr := h.index.FindRoadmapEntry(defaultProject, part)
			if errors.Is(rerr, store.ErrNotFound) {
				return nil, fmt.Errorf("dependency ticket %q not found", part)
			}
			if rerr != nil {
				return nil, rerr
			}
			// Dependency lookup may read across projects, but must not create
			// a ticket outside the primary ticket's authorized project.
			if (scopeProject != "" && rmProj != scopeProject) || (scopeProjects != nil && !slices.Contains(scopeProjects, rmProj)) {
				return nil, store.ErrNotFound
			}
			if selfID == rmProj+":"+rmEntry.RepoKey {
				return nil, fmt.Errorf("ticket %s cannot depend on itself", selfID)
			}
			if existing, ok := h.findMaterializedRoadmapTicket(rmProj, rmEntry.RepoKey); ok {
				if existing.ID == selfID {
					return nil, fmt.Errorf("ticket %s cannot depend on itself", selfID)
				}
			} else if len(rmEntry.Body) > model.MaxBodyBytes {
				return nil, fmt.Errorf("ticket body exceeds %d bytes", model.MaxBodyBytes)
			}
			pending = append(pending, plannedDependency{raw: part, project: rmProj, key: rmEntry.RepoKey})
		}
	}
	return pending, nil
}

// resolveDependencyIDs validates raw tokens and materializes roadmap targets. The returned
// lookups are re-resolved under the store lock by the checked write.
func (h *Hub) resolveDependencyIDs(selfID, defaultProject, scopeProject string, scopeProjects []string, actor string, raw []string) ([]preparedDependency, error) {
	return h.resolveDependencyIDsFor(nil, selfID, defaultProject, scopeProject, scopeProjects, actor, raw)
}

func (h *Hub) resolveDependencyIDsFor(cs *compositeUpdate, selfID, defaultProject, scopeProject string, scopeProjects []string, actor string, raw []string) ([]preparedDependency, error) {
	pending, err := h.planDependencies(selfID, defaultProject, scopeProject, scopeProjects, raw)
	if err != nil {
		return nil, err
	}
	out := make([]preparedDependency, 0, len(pending))
	for _, dep := range pending {
		if dep.key == "" {
			out = append(out, preparedDependency{raw: dep.raw, lookup: dep.raw})
			continue
		}
		tk, _, err := h.materializeRoadmapEntryFor(cs, MaterializeRoadmapInput{Project: dep.project, RepoKey: dep.key, Actor: actor})
		if err != nil {
			return nil, err
		}
		out = append(out, preparedDependency{raw: dep.raw, lookup: tk.ID})
	}
	return out, nil
}

// splitDependencyTokens splits comma-separated raw entries into trimmed, non-empty tokens.
func splitDependencyTokens(raw []string) []string {
	var out []string
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// createWithDependencies creates a ticket. Ordinary creates (no items) never build the graph;
// otherwise the links are checked under the store lock before anything is written.
func (h *Hub) createWithDependencies(tmpl model.Ticket, prepare func(boardType string, t *model.Ticket) error, principal, actor string, items []preparedDependency) (model.Ticket, error) {
	if len(items) == 0 {
		return h.store.CreateTicketPrepared(tmpl, prepare, nil)
	}
	return h.store.CreateTicketPrepared(tmpl, prepare, func(g *store.DependencyGraph, t *model.Ticket) error {
		for _, item := range items {
			targetID, status, _ := g.Resolve(item.lookup)
			if status != model.ResolutionResolved {
				return fmt.Errorf("dependency ticket %q not found", item.raw)
			}
			if targetID == t.ID {
				return fmt.Errorf("ticket %s cannot depend on itself", t.ID)
			}
			if slices.Contains(t.DependsOn, targetID) {
				continue
			}
			t.DependsOn = append(t.DependsOn, targetID)
			if principal != "" {
				t.DependencyDeclarations = append(t.DependencyDeclarations, model.DependencyDeclaration{
					Target: targetID, Project: t.Project, Principal: principal, Actor: actor, DeclaredAt: t.CreatedAt,
				})
			}
			if g.HasPath(targetID, t.ID) {
				return fmt.Errorf("adding dependency %q on %s would create a dependency cycle", item.raw, t.ID)
			}
		}
		return nil
	})
}

// dependsOnResolvesTo reports whether any existing entry resolves to targetID under g.
func dependsOnResolvesTo(g *store.DependencyGraph, dependsOn []string, targetID string) bool {
	for _, entry := range dependsOn {
		if id, st, _ := g.Resolve(entry); st == model.ResolutionResolved && id == targetID {
			return true
		}
	}
	return false
}

// applyDependencyEdits applies adds, then removes, to t.DependsOn under the locked graph g and
// refuses cycles only for net-new resolved targets present in the proposed final set.
func applyDependencyEdits(g *store.DependencyGraph, t *model.Ticket, addItems []preparedDependency, removeTokens []string, principal, actor string) error {
	preResolved := map[string]bool{}
	for _, entry := range t.DependsOn {
		if id, st, _ := g.Resolve(entry); st == model.ResolutionResolved {
			preResolved[id] = true
		}
	}
	// Prune orphans against the original list first so a stale declaration cannot make a new link look attributed.
	t.DependencyDeclarations = model.PruneDependencyDeclarations(t.DependsOn, t.DependencyDeclarations)
	type addedLink struct{ target, raw string }
	var added []addedLink
	now := time.Now().UTC()
	for _, item := range addItems {
		targetID, st, _ := g.Resolve(item.lookup)
		if st != model.ResolutionResolved {
			return fmt.Errorf("dependency ticket %q not found", item.raw)
		}
		if targetID == t.ID {
			return fmt.Errorf("ticket %s cannot depend on itself", t.ID)
		}
		if dependsOnResolvesTo(g, t.DependsOn, targetID) {
			continue
		}
		t.DependsOn = append(t.DependsOn, targetID)
		if principal != "" {
			t.DependencyDeclarations = append(t.DependencyDeclarations, model.DependencyDeclaration{
				Target: targetID, Project: t.Project, Principal: principal, Actor: actor, DeclaredAt: now,
			})
		}
		added = append(added, addedLink{target: targetID, raw: item.raw})
	}
	for _, raw := range removeTokens {
		rmTarget, rmStatus, rmKey := g.Resolve(raw)
		var kept []string
		for _, entry := range t.DependsOn {
			eTarget, eStatus, eKey := g.Resolve(entry)
			var drop bool
			if rmStatus == model.ResolutionResolved {
				drop = eStatus == model.ResolutionResolved && eTarget == rmTarget
			} else {
				drop = eStatus != model.ResolutionResolved && rmKey != "" && eKey == rmKey
			}
			if !drop {
				kept = append(kept, entry)
			}
		}
		t.DependsOn = kept
	}
	t.DependencyDeclarations = model.PruneDependencyDeclarations(t.DependsOn, t.DependencyDeclarations)
	finalResolved := map[string]bool{}
	for _, entry := range t.DependsOn {
		if id, st, _ := g.Resolve(entry); st == model.ResolutionResolved {
			finalResolved[id] = true
		}
	}
	for _, a := range added {
		if !finalResolved[a.target] || preResolved[a.target] {
			continue
		}
		if g.HasPath(a.target, t.ID) {
			return fmt.Errorf("adding dependency %q on %s would create a dependency cycle", a.raw, t.ID)
		}
	}
	return nil
}

// enrichStatusChangePayload adds lifecycle transitions, fulfillment states, and the eligible
// lifecycle subscribers of a ticket.status_changed event payload.
func (h *Hub) enrichStatusChangePayload(payload map[string]any, updated model.Ticket, oldStatus string, oldReq *model.HumanRequest) {
	fired := model.ClassifyLifecycleTransitions(oldStatus, updated.Status, oldReq, updated.Request)
	if fired == nil {
		fired = []string{}
	}
	oldFul := model.StatusFulfillment(oldStatus, oldReq)
	newFul := model.DependencyFulfillment(updated)
	payload["transitions"] = fired
	payload["fulfillment"] = newFul
	payload["previous_fulfillment"] = oldFul
	h.setStatusDutyProjects(payload, updated, updated.Status)
	if updated.Draft {
		return
	}
	subs, err := h.index.LifecycleSubscribersForTransitions(updated.ID, fired, true)
	if err == nil && len(subs) > 0 {
		payload["lifecycle_subscribers"] = subs
	}
}

// notifyDependentsFulfillmentChanged announces fulfillment changes of blocker to its direct,
// non-terminal dependents. It never changes any dependent's status or dependency rows.
func (h *Hub) notifyDependentsFulfillmentChanged(updated model.Ticket, oldFul, newFul, actor string) {
	h.notifyDependentsFulfillmentChangedWith(updated, oldFul, newFul, actor, func(ev model.Event) {
		_, _ = h.index.AppendEvent(ev)
	})
}

// notifyDependentsFulfillmentChangedWith is notifyDependentsFulfillmentChanged with each
// dependent event passed to emit instead of appended on its own.
func (h *Hub) notifyDependentsFulfillmentChangedWith(updated model.Ticket, oldFul, newFul, actor string, emit func(model.Event)) {
	if oldFul == newFul {
		return
	}
	if newFul != model.FulfillmentFulfilled && newFul != model.FulfillmentDeclined && oldFul != model.FulfillmentFulfilled {
		return
	}
	deps, err := h.index.DependentTickets(updated.ID)
	if err != nil || len(deps) == 0 {
		return
	}
	for _, dep := range deps {
		depBType := model.BoardTypeManaged
		if proj, perr := h.store.GetProject(dep.Project); perr == nil {
			depBType = proj.EffectiveType()
		}
		if model.IsTerminalStatusForType(depBType, dep.Status) {
			continue
		}
		var evType string
		payload := map[string]any{
			"blocker_id":           updated.ID,
			"blocker_display_id":   updated.DisplayID(),
			"blocker_status":       updated.Status,
			"all_resolved":         false,
			"fulfillment":          newFul,
			"previous_fulfillment": oldFul,
		}
		switch {
		case newFul == model.FulfillmentFulfilled:
			unfulfilled := make([]string, 0)
			edges, eerr := h.index.DependencyEdgesForTickets([]string{dep.ID})
			if eerr != nil {
				continue
			}
			for _, e := range edges {
				if e.TicketID != dep.ID {
					continue
				}
				bt, _, gerr := h.index.GetTicket(e.DependsOnID)
				if gerr != nil || model.DependencyFulfillment(bt) != model.FulfillmentFulfilled {
					if !slices.Contains(unfulfilled, e.DependsOnID) {
						unfulfilled = append(unfulfilled, e.DependsOnID)
					}
				}
			}
			allResolved := len(unfulfilled) == 0
			evType = "ticket.dependency_resolved"
			if allResolved {
				evType = "ticket.all_dependencies_resolved"
			}
			payload["all_resolved"] = allResolved
			payload["unfulfilled_blockers"] = unfulfilled
		case newFul == model.FulfillmentDeclined:
			evType = "ticket.dependency_declined"
		default:
			evType = "ticket.dependency_unfulfilled"
		}
		emit(model.Event{
			Type:           evType,
			Project:        dep.Project,
			TicketID:       dep.ID,
			DisplayID:      dep.DisplayID(),
			Status:         dep.Status,
			Kind:           dep.Kind,
			Actor:          actor,
			LifecycleState: dep.LifecycleState,
			Watchers:       dep.Watchers,
			Topics:         dep.Topics,
			Payload:        payload,
		})
	}
}

// SetLifecycleSubscription upserts a project's lifecycle subscription on a ticket. The canonical
// sidecar is written before the SQLite index.
func (h *Hub) SetLifecycleSubscription(ticketID, project string, transitions []string, principal string) (string, model.LifecycleSubscription, error) {
	project = strings.ToLower(strings.TrimSpace(project))
	if project == "" || project == model.InboxProject {
		return "", model.LifecycleSubscription{}, fmt.Errorf("a subscribing project is required and cannot be %q", model.InboxProject)
	}
	if _, err := h.store.GetProject(project); err != nil {
		return "", model.LifecycleSubscription{}, err
	}
	norm, err := model.NormalizeLifecycleTransitions(transitions)
	if err != nil {
		return "", model.LifecycleSubscription{}, err
	}
	id, sub, err := h.store.SetLifecycleSubscription(ticketID, model.LifecycleSubscription{
		Project:     project,
		Transitions: norm,
		Subscriber:  strings.TrimSpace(principal),
	})
	if err != nil {
		return "", model.LifecycleSubscription{}, err
	}
	if err := h.index.UpsertLifecycleSubscription(id, sub); err != nil {
		return id, sub, fmt.Errorf("index lifecycle subscription after disk write (run reindex): %w", err)
	}
	return id, sub, nil
}

// RemoveLifecycleSubscription deletes a project's lifecycle subscription, canonical sidecar first.
func (h *Hub) RemoveLifecycleSubscription(ticketID, project string) (string, bool, error) {
	id, removed, err := h.store.RemoveLifecycleSubscription(ticketID, strings.ToLower(strings.TrimSpace(project)))
	if err != nil {
		return "", false, err
	}
	if err := h.index.DeleteLifecycleSubscription(id, strings.ToLower(strings.TrimSpace(project))); err != nil {
		return id, removed, fmt.Errorf("index lifecycle subscription removal after disk write (run reindex): %w", err)
	}
	return id, removed, nil
}

// ListLifecycleSubscriptions returns the canonical ticket ID and its lifecycle subscriptions.
func (h *Hub) ListLifecycleSubscriptions(ticketID string) (string, []model.LifecycleSubscription, error) {
	return h.store.ListLifecycleSubscriptions(ticketID)
}

// AddComment appends a comment to canonical Markdown first, updates SQLite + FTS5, and publishes an event.
func (h *Hub) AddComment(id string, in AddCommentInput) (model.Ticket, model.Comment, bool, error) {
	return h.addComment(id, in, nil, nil)
}

// AddCommentRevision appends a plain reply bound to the revision token in in.Revision. The store
// classifies the token under its lock and sets seen_comments for the author. An idempotent retry
// replays the recorded comment only when it matches (§4.4). Any other hit returns
// ErrIdempotencyConflict and writes nothing.
func (h *Hub) AddCommentRevision(id string, in AddCommentInput) (model.Ticket, model.Comment, bool, error) {
	if strings.TrimSpace(in.Revision) == "" {
		return model.Ticket{}, model.Comment{}, false, fmt.Errorf("%w: revision is required", model.ErrInvalidRevision)
	}
	return h.addComment(id, in, nil, nil)
}

// revisionReplayMatches reports whether an idempotency hit may replay for a revision-bound reply
// (§4.4 step 4): the row names this ticket by canonical ID or an alias, the key is a comment, the
// comment is stored on this ticket with the same kind (a response when wantResponse, a plain
// comment otherwise), and its revision equals the token sent.
func revisionReplayMatches(existing model.Ticket, rowTicket, resType, resID, token string, wantResponse bool, idx interface {
	GetComment(ticketID, commentID string) (model.Comment, error)
}) bool {
	if resType != "comment" || rowTicket == "" {
		return false
	}
	if rowTicket != existing.ID && !slicesContainsFold(existing.Aliases, rowTicket) {
		return false
	}
	c, err := idx.GetComment(existing.ID, resID)
	if err != nil || c.TicketID != existing.ID || (c.Response != nil) != wantResponse {
		return false
	}
	return c.Revision == token
}

// slicesContainsFold reports whether want equals an element of list, ignoring case.
func slicesContainsFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}

// preparedComment is a comment written to canonical Markdown but not yet indexed.
type preparedComment struct {
	updated model.Ticket
	comment model.Comment
	ev      model.Event
	vis     string
	// replay is set when an idempotency key matched an existing comment.
	replay *model.Comment
	ticket model.Ticket
}

// prepareComment runs addComment's checks and canonical write, and builds the
// comment.created event without indexing or publishing it.
func (h *Hub) prepareComment(id string, in AddCommentInput, resp *model.RequestResponse, decide store.ResponseDecider) (preparedComment, error) {
	if strings.TrimSpace(in.Actor) == "" {
		return preparedComment{}, fmt.Errorf("actor is required")
	}
	if strings.TrimSpace(in.Body) == "" {
		return preparedComment{}, fmt.Errorf("comment body is required")
	}
	if len(in.Body) > model.MaxBodyBytes {
		return preparedComment{}, fmt.Errorf("comment body exceeds %d bytes", model.MaxBodyBytes)
	}
	vis := strings.TrimSpace(in.Visibility)
	if vis == "" {
		vis = model.VisibilityInternal
	}
	if vis != model.VisibilityInternal && vis != model.VisibilityPublic {
		return preparedComment{}, fmt.Errorf("invalid visibility %q (must be %q or %q)", in.Visibility, model.VisibilityInternal, model.VisibilityPublic)
	}

	existing, existingComments, err := h.GetTicket(id, in.ScopeProject)
	if err != nil {
		// A revision-bound reply never materializes a roadmap entry: a token can only name a
		// ticket that already exists (§4.4 step 2).
		if errors.Is(err, store.ErrNotFound) && in.Revision == "" {
			if rmProj, rmEntry, rerr := h.index.FindRoadmapEntry(in.ScopeProject, id); rerr == nil {
				if in.ScopeProject != "" && in.ScopeProject != rmProj {
					return preparedComment{}, store.ErrNotFound
				}
				if _, exists := h.findMaterializedRoadmapTicket(rmProj, rmEntry.RepoKey); !exists {
					if in.ParentID != "" {
						return preparedComment{}, fmt.Errorf("parent comment %q not found", in.ParentID)
					}
					if in.CloseIssue || vis == model.VisibilityPublic {
						return preparedComment{}, errors.New("public comments are only supported on GitHub-sourced tickets")
					}
				}
				matTk, _, merr := h.MaterializeRoadmapEntry(MaterializeRoadmapInput{
					Project: rmProj,
					RepoKey: rmEntry.RepoKey,
					Actor:   in.Actor,
				})
				if merr != nil {
					return preparedComment{}, merr
				}
				existing, existingComments, err = h.GetTicket(matTk.ID, in.ScopeProject)
			}
		}
		if err != nil {
			return preparedComment{}, err
		}
	}

	var revToken string
	if in.Revision != "" {
		rev, err := model.ParseTicketRevision(in.Revision)
		if err != nil {
			return preparedComment{}, err
		}
		revToken = model.FormatTicketRevision(rev)
		if in.IdempotencyKey != "" {
			resType, resID, rowTicket, ok, err := h.index.LookupIdempotencyRecord(in.IdempotencyKey)
			if err != nil {
				return preparedComment{}, err
			}
			if ok {
				// On a hit the key decides and the token is not classified (§4.4).
				if !revisionReplayMatches(existing, rowTicket, resType, resID, revToken, resp != nil, h.index) {
					return preparedComment{}, ErrIdempotencyConflict
				}
				c, err := h.index.GetComment(existing.ID, resID)
				if err != nil {
					return preparedComment{}, ErrIdempotencyConflict
				}
				return preparedComment{replay: &c, ticket: existing}, nil
			}
		}
	} else if in.IdempotencyKey != "" {
		resType, resID, rowTicket, ok, err := h.index.LookupIdempotencyRecord(in.IdempotencyKey)
		if err != nil {
			return preparedComment{}, err
		}
		if ok && resType == "comment" && (rowTicket == "" || rowTicket == existing.ID) {
			c, err := h.index.GetComment(existing.ID, resID)
			if err == nil && c.TicketID == existing.ID {
				if (c.Response != nil) != (resp != nil) {
					return preparedComment{}, idempotencyKindConflict(in.IdempotencyKey)
				}
				return preparedComment{replay: &c, ticket: existing}, nil
			}
		}
	}

	if in.CloseIssue && vis != model.VisibilityPublic {
		return preparedComment{}, errors.New("close_issue requires visibility=public")
	}
	if vis == model.VisibilityPublic && !existing.IsGitHub() {
		return preparedComment{}, fmt.Errorf("public comments are only supported on GitHub-sourced tickets")
	}

	// Merge explicit --to targets with inline @<project> mentions that match adopted projects.
	adoptedSet := make(map[string]bool)
	if projs, perr := h.store.ListProjects(); perr == nil {
		for _, p := range projs {
			adoptedSet[p.Slug] = true
		}
	}
	var targets []string
	seenTarget := make(map[string]bool)
	addTarget := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		norm := model.CanonicalProject(raw)
		if norm == "" {
			norm = strings.ToLower(raw)
		}
		if !seenTarget[norm] {
			seenTarget[norm] = true
			targets = append(targets, norm)
		}
	}
	for _, t := range in.To {
		addTarget(t)
	}
	for _, m := range model.ExtractProjectMentions(in.Body) {
		if adoptedSet[m] {
			addTarget(m)
		}
	}

	var extraWatchers []string
	for _, tgt := range targets {
		if adoptedSet[tgt] {
			extraWatchers = append(extraWatchers, "project:"+tgt)
		} else {
			extraWatchers = append(extraWatchers, tgt)
		}
	}

	autoWatch := !in.NoWatch
	if autoWatch {
		actorProj := model.CanonicalProject(in.Actor)
		if actorProj != "" && actorProj != existing.Project {
			if len(existing.Targets) > 0 && slices.Contains(existing.Targets, actorProj) {
				autoWatch = false
			} else {
				watcherProjs := make(map[string]bool, len(existing.Watchers))
				for _, w := range existing.Watchers {
					if wp := model.CanonicalProject(w); wp != "" {
						watcherProjs[wp] = true
					}
				}
				if len(watcherProjs) >= 4 {
					autoWatch = false
				}
			}
		}
	}

	tmpl := model.Comment{
		Author:     in.Actor,
		Body:       in.Body,
		ParentID:   in.ParentID,
		To:         targets,
		Response:   resp,
		Provenance: strings.TrimSpace(in.Provenance),
		Trust:      strings.TrimSpace(in.Trust),
	}
	if vis == model.VisibilityPublic {
		tmpl.Visibility = model.VisibilityPublic
		tmpl.ExternalState = model.ExternalStatePendingApproval
		tmpl.CloseIssue = in.CloseIssue
	} else if existing.IsGitHub() || in.Visibility != "" {
		// Never leak triage notes to a public tracker: GitHub-sourced tickets default to internal.
		tmpl.Visibility = model.VisibilityInternal
	}
	var updated model.Ticket
	var comment model.Comment
	switch {
	case decide != nil && in.Revision != "":
		updated, comment, _, err = h.store.AddResponseRevisionWithDecision(existing.ID, tmpl, in.Revision, autoWatch, extraWatchers, h.now(), decide)
	case decide != nil:
		updated, comment, err = h.store.AddResponseWithDecision(existing.ID, tmpl, autoWatch, extraWatchers, decide)
	case in.Revision != "":
		updated, comment, _, err = h.store.AddCommentRevisionRecord(existing.ID, tmpl, in.Revision, autoWatch, extraWatchers, h.now())
	default:
		updated, comment, err = h.store.AddCommentRecord(existing.ID, tmpl, autoWatch, extraWatchers)
	}
	if err != nil {
		return preparedComment{}, err
	}

	allComments := append(append([]model.Comment{}, existingComments...), comment)
	rootID := model.CommentRootID(allComments, comment.ID)
	payload := map[string]any{
		"comment_id": comment.ID,
		"root_id":    rootID,
	}
	if comment.ParentID != "" {
		payload["parent_id"] = comment.ParentID
		for _, ec := range existingComments {
			if ec.ID == comment.ParentID && ec.Author != "" {
				payload["parent_author"] = ec.Author
				break
			}
		}
	}
	if len(comment.To) > 0 {
		payload["to"] = comment.To
	}
	if comment.Visibility != "" {
		payload["visibility"] = comment.Visibility
	}
	if comment.ExternalState != "" {
		payload["external_state"] = comment.ExternalState
	}

	return preparedComment{updated: updated, comment: comment, vis: vis, ev: model.Event{
		Type:      "comment.created",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     in.Actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload:   payload,
	}}, nil
}

// indexResponseEvents appends a response's events to batch in order: the response_recorded
// event, then ticket.status_changed and the dependency notifications when the status changed.
// The batch publishes them on release, after the canonical write. Transition and previous
// state come from rd, which was read under the store lock.
func (h *Hub) indexResponseEvents(batch *index.EventBatch, prep preparedComment, rd *responseDecision, actor string) error {
	updated := prep.updated
	rd.transitioned = updated.Status != rd.prevStatus
	if _, err := batch.AppendEvent(model.Event{
		Type:      "ticket.response_recorded",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload: map[string]any{
			"ticket_id":    updated.ID,
			"display_id":   updated.DisplayID(),
			"project":      updated.Project,
			"request_type": rd.reqType,
			"outcome":      rd.outcome,
			"comment_id":   prep.comment.ID,
			"status":       updated.Status,
		},
	}); err != nil {
		return err
	}
	if !rd.transitioned {
		return nil
	}
	payload := map[string]any{"title": updated.Title, "from": rd.prevStatus, "to": updated.Status}
	h.enrichStatusChangePayload(payload, updated, rd.prevStatus, rd.prevReq)
	var watchers, topics []string
	if !updated.Draft && updated.Status != "paused" {
		watchers, topics = updated.Watchers, updated.Topics
	}
	if _, err := batch.AppendEvent(model.Event{
		Type:      "ticket.status_changed",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     actor,
		Watchers:  watchers,
		Topics:    topics,
		Payload:   payload,
	}); err != nil {
		return err
	}
	var emitErr error
	h.notifyDependentsFulfillmentChangedWith(updated, model.StatusFulfillment(rd.prevStatus, rd.prevReq), model.DependencyFulfillment(updated), actor, func(ev model.Event) {
		if emitErr == nil {
			_, emitErr = batch.AppendEvent(ev)
		}
	})
	return emitErr
}

// addComment is the shared body of AddComment and RecordResponse. A non-nil resp
// is written as the comment's response record.
func (h *Hub) addComment(id string, in AddCommentInput, resp *model.RequestResponse, rd *responseDecision) (model.Ticket, model.Comment, bool, error) {
	// An idempotency key reserves its write while in flight: a concurrent duplicate is refused
	// instead of racing past the lookup and writing a second comment.
	if key := strings.TrimSpace(in.IdempotencyKey); key != "" {
		reserveKey := "idem-comment:" + key
		if !h.tryAcquireOutboxLock(reserveKey) {
			return model.Ticket{}, model.Comment{}, false, fmt.Errorf("%w: idempotency key %q is already in flight", ErrOutboxConflict, key)
		}
		defer h.releaseOutboxLock(reserveKey)
	}
	var decide store.ResponseDecider
	if rd != nil {
		decide = rd.decide
	}
	prep, err := h.prepareComment(id, in, resp, decide)
	if err != nil {
		return model.Ticket{}, model.Comment{}, false, err
	}
	if prep.replay != nil {
		return prep.ticket, *prep.replay, true, nil
	}
	updated, comment, vis := prep.updated, prep.comment, prep.vis
	batch := h.index.BeginEventBatch()
	_, err = batch.AddCommentAndEvent(updated, comment, prep.ev, in.IdempotencyKey)
	if err == nil && rd != nil {
		err = h.indexResponseEvents(batch, prep, rd, in.Actor)
	}
	batch.Release()
	if err != nil {
		return model.Ticket{}, model.Comment{}, false, fmt.Errorf("index comment after disk write (run reindex): %w", err)
	}
	h.def.cancelTicket(updated.ID)
	if in.Revision != "" {
		// A revision-bound reply records the read, so it acknowledges the pair like an ack.
		h.cancelTicketWatchGrace(model.CanonicalProject(in.Actor), updated.ID)
	}

	if vis == model.VisibilityPublic && !h.requireHumanApproval(updated.Project) {
		if pub := h.commentPublisher(); pub != nil {
			lockKey := updated.ID + "/" + comment.ID
			if !h.tryAcquireOutboxLock(lockKey) {
				return updated, comment, false, fmt.Errorf("%w: %s is already in flight", ErrOutboxConflict, lockKey)
			}
			defer h.releaseOutboxLock(lockKey)

			// Re-read after acquiring the lock in case a concurrent approve/reject settled it
			// in the window between publishing comment.created and acquiring the lock.
			latest, err := h.index.GetComment(updated.ID, comment.ID)
			if err != nil {
				return updated, comment, false, err
			}
			if !isOutboxActionable(latest) {
				return updated, latest, false, fmt.Errorf("%w: comment %s is %s/%s", ErrOutboxConflict, lockKey, latest.EffectiveVisibility(), latest.ExternalState)
			}

			updated, comment, err = h.publishOutboxComment(context.Background(), updated, latest, latest.Body, "", latest.CloseIssue, pub)
			if err != nil {
				return updated, comment, false, err
			}
		}
	}

	return updated, comment, false, nil
}

func (h *Hub) requireHumanApproval(project string) bool {
	proj, err := h.store.GetProject(project)
	if err != nil || proj.Sync == nil || proj.Sync.GitHub == nil {
		return true
	}
	return proj.Sync.GitHub.EffectiveRequireHumanApproval()
}

// ListOutboxComments returns pending_approval and failed public comments ordered oldest-first.
func (h *Hub) ListOutboxComments(scopeProject string) ([]model.Comment, error) {
	return h.index.ListOutboxComments(scopeProject)
}

// ApproveOutboxComment publishes a pending or failed public comment via the configured publisher
// (optionally updating its body) and records published or failed state in canonical Markdown first.
func (h *Hub) ApproveOutboxComment(ctx context.Context, ticketID, commentID string, in ApproveOutboxCommentInput) (model.Ticket, model.Comment, error) {
	existing, _, err := h.GetTicket(ticketID, in.ScopeProject)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if !existing.IsGitHub() || existing.ExternalRef == nil {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("ticket %s is not GitHub-sourced", existing.ID)
	}
	comment, err := h.index.GetComment(existing.ID, commentID)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	lockKey := existing.ID + "/" + comment.ID
	if !h.tryAcquireOutboxLock(lockKey) {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: %s is already in flight", ErrOutboxConflict, lockKey)
	}
	defer h.releaseOutboxLock(lockKey)

	// Re-read after acquiring the lock to avoid racing with a just-finished transition.
	comment, err = h.index.GetComment(existing.ID, comment.ID)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if !isOutboxActionable(comment) {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: comment %s is %s/%s", ErrOutboxConflict, lockKey, comment.EffectiveVisibility(), comment.ExternalState)
	}

	finalBody := comment.Body
	if in.Body != nil {
		if strings.TrimSpace(*in.Body) == "" {
			return model.Ticket{}, model.Comment{}, errors.New("comment body cannot be empty")
		}
		if len(*in.Body) > model.MaxBodyBytes {
			return model.Ticket{}, model.Comment{}, fmt.Errorf("comment body exceeds %d bytes", model.MaxBodyBytes)
		}
		finalBody = *in.Body
	}

	pub := h.commentPublisher()
	if pub == nil {
		return model.Ticket{}, model.Comment{}, errors.New("outbound comment publisher is not configured")
	}
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "human"
	}

	closeIssue := comment.CloseIssue
	if in.CloseIssueOverride != nil {
		closeIssue = *in.CloseIssueOverride
	} else if in.CloseIssue {
		closeIssue = true
	}

	return h.publishOutboxComment(ctx, existing, comment, finalBody, actor, closeIssue, pub)
}

func (h *Hub) publishOutboxComment(ctx context.Context, ticket model.Ticket, comment model.Comment, finalBody, approvedBy string, closeIssue bool, pub CommentPublisher) (model.Ticket, model.Comment, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pubCtx, cancel := context.WithTimeout(ctx, outboxPublishTimeout)
	defer cancel()

	res, pubErr := pub.PublishComment(pubCtx, *ticket.ExternalRef, finalBody)
	if pubErr != nil {
		updated, updatedComment, uerr := h.store.UpdateComment(ticket.ID, comment.ID, func(c *model.Comment) error {
			c.Body = finalBody
			c.Visibility = model.VisibilityPublic
			c.ExternalState = model.ExternalStateFailed
			return nil
		})
		if uerr != nil {
			return model.Ticket{}, model.Comment{}, fmt.Errorf("publish failed (%v) and failed to record state: %w", pubErr, uerr)
		}
		actor := approvedBy
		if actor == "" {
			actor = comment.Author
		}
		_, ierr := h.index.UpdateCommentAndEvent(updated, updatedComment, model.Event{
			Type:      "comment.publish_failed",
			Project:   updated.Project,
			TicketID:  updated.ID,
			DisplayID: updated.DisplayID(),
			Status:    updated.Status,
			Kind:      updated.Kind,
			Actor:     actor,
			Watchers:  updated.Watchers,
			Topics:    updated.Topics,
			Payload: map[string]any{
				"comment_id":     updatedComment.ID,
				"external_state": updatedComment.ExternalState,
				"error":          pubErr.Error(),
			},
		})
		if ierr != nil {
			return updated, updatedComment, fmt.Errorf("index comment after disk write (run reindex): %w", ierr)
		}
		return updated, updatedComment, fmt.Errorf("publish comment: %w", pubErr)
	}

	updated, updatedComment, uerr := h.store.UpdateComment(ticket.ID, comment.ID, func(c *model.Comment) error {
		if finalBody != c.Body {
			c.EditHistory = append(c.EditHistory, model.CommentRevision{
				Body:     c.Body,
				EditedBy: approvedBy,
				EditedAt: time.Now().UTC(),
			})
		}
		c.Body = finalBody
		c.Visibility = model.VisibilityPublic
		c.ExternalState = model.ExternalStatePublished
		c.ExternalID = res.ExternalID
		c.ExternalURL = res.ExternalURL
		if approvedBy != "" {
			c.ApprovedBy = approvedBy
		}
		return nil
	})
	if uerr != nil {
		return model.Ticket{}, model.Comment{}, uerr
	}
	actor := approvedBy
	if actor == "" {
		actor = comment.Author
	}
	_, ierr := h.index.UpdateCommentAndEvent(updated, updatedComment, model.Event{
		Type:      "comment.published",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload: map[string]any{
			"comment_id":     updatedComment.ID,
			"external_state": updatedComment.ExternalState,
			"external_id":    updatedComment.ExternalID,
			"external_url":   updatedComment.ExternalURL,
			"approved_by":    updatedComment.ApprovedBy,
		},
	})
	if ierr != nil {
		return updated, updatedComment, fmt.Errorf("index comment after disk write (run reindex): %w", ierr)
	}

	if closeIssue && updated.ExternalRef != nil {
		closer := h.issueCloserOrNil()
		if closer == nil {
			return updated, updatedComment, errors.New("close issue: external issue closer is not configured")
		}
		repo, numStr, ok := strings.Cut(updated.ExternalRef.Key, "#")
		num, convErr := strconv.Atoi(numStr)
		if !ok || repo == "" || convErr != nil || num <= 0 {
			return updated, updatedComment, fmt.Errorf("close issue: invalid external_ref key %q", updated.ExternalRef.Key)
		}
		if closeErr := closer.CloseIssue(pubCtx, repo, num); closeErr != nil {
			return updated, updatedComment, fmt.Errorf("close issue: %w", closeErr)
		}
		if closedTk, uerr := h.store.UpdateTicket(updated.ID, func(t *model.Ticket) error {
			if t.ExternalRef != nil {
				r := *t.ExternalRef
				r.State = "closed"
				t.ExternalRef = &r
			}
			return nil
		}); uerr == nil {
			updated = closedTk
			_, _ = h.index.UpsertTicketAndEvent(updated, model.Event{
				Type:      "ticket.updated",
				Project:   updated.Project,
				TicketID:  updated.ID,
				DisplayID: updated.DisplayID(),
				Status:    updated.Status,
				Kind:      updated.Kind,
				Actor:     actor,
				Watchers:  updated.Watchers,
				Topics:    updated.Topics,
				Payload:   map[string]any{"external_state": "closed"},
			}, "")
		}
	}

	if updated.LifecycleState == string(lifecycle.StateAwaitingOutbox) {
		if cleared, cerr := h.transitionLifecycle(ctx, updated.ID, lifecycle.EventPublishOutbox, lifecycle.PublishOutboxInput{
			TicketID:      updated.ID,
			HumanActor:    actor,
			CloseExternal: closeIssue,
		}, actor, "ticket.cleared", ""); cerr == nil {
			updated = cleared
		}
	}
	return updated, updatedComment, nil
}

// RejectOutboxComment converts a pending or failed public comment to visibility: internal,
// external_state: rejected without deleting its content.
func (h *Hub) RejectOutboxComment(ticketID, commentID string, in RejectOutboxCommentInput) (model.Ticket, model.Comment, error) {
	existing, _, err := h.GetTicket(ticketID, in.ScopeProject)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	comment, err := h.index.GetComment(existing.ID, commentID)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	lockKey := existing.ID + "/" + comment.ID
	if !h.tryAcquireOutboxLock(lockKey) {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: %s is already in flight", ErrOutboxConflict, lockKey)
	}
	defer h.releaseOutboxLock(lockKey)

	comment, err = h.index.GetComment(existing.ID, comment.ID)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if !isOutboxActionable(comment) {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: comment %s is %s/%s", ErrOutboxConflict, lockKey, comment.EffectiveVisibility(), comment.ExternalState)
	}

	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "human"
	}

	updated, updatedComment, err := h.store.UpdateComment(existing.ID, comment.ID, func(c *model.Comment) error {
		c.Visibility = model.VisibilityInternal
		c.ExternalState = model.ExternalStateRejected
		return nil
	})
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	_, err = h.index.UpdateCommentAndEvent(updated, updatedComment, model.Event{
		Type:      "comment.rejected",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload: map[string]any{
			"comment_id":     updatedComment.ID,
			"visibility":     updatedComment.Visibility,
			"external_state": updatedComment.ExternalState,
		},
	})
	if err != nil {
		return updated, updatedComment, fmt.Errorf("index comment after disk write (run reindex): %w", err)
	}
	return updated, updatedComment, nil
}

func isOutboxActionable(c model.Comment) bool {
	if c.EffectiveVisibility() != model.VisibilityPublic {
		return false
	}
	return c.ExternalState == model.ExternalStatePendingApproval || c.ExternalState == model.ExternalStateFailed
}

// SetCommentResolved resolves or reopens a comment branch on disk, updates SQLite, and publishes an event.
func (h *Hub) SetCommentResolved(ticketID, commentID string, in ResolveCommentInput) (model.Ticket, model.Comment, error) {
	if strings.TrimSpace(in.Actor) == "" {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("actor is required")
	}
	existing, _, err := h.GetTicket(ticketID, in.ScopeProject)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	updated, comment, err := h.store.SetCommentResolved(existing.ID, commentID, in.Actor, in.Resolved)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	evType := "comment.reopened"
	if comment.Resolved {
		evType = "comment.resolved"
	}
	payload := map[string]any{
		"comment_id": comment.ID,
		"resolved":   comment.Resolved,
	}
	if comment.ParentID != "" {
		payload["parent_id"] = comment.ParentID
	}

	_, err = h.index.UpdateCommentAndEvent(updated, comment, model.Event{
		Type:      evType,
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     in.Actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload:   payload,
	})
	if err != nil {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("index comment update after disk write (run reindex): %w", err)
	}

	return updated, comment, nil
}

// GetTicket retrieves a ticket + comments, enforcing optional project scope (404 on mismatch).
func (h *Hub) GetTicket(id, scopeProject string) (model.Ticket, []model.Comment, error) {
	t, comments, err := h.index.GetTicket(id)
	if err != nil {
		return model.Ticket{}, nil, err
	}
	if scopeProject != "" && t.Project != scopeProject {
		return model.Ticket{}, nil, store.ErrNotFound
	}
	return t, comments, nil
}

// ListTickets lists tickets matching f.
func (h *Hub) ListTickets(f index.ListFilter) ([]model.Ticket, error) {
	return h.index.ListTickets(f)
}

// HumanQueue returns the Needs You request set in queue order (priority, human_rank, created_at, id).
// projects narrows the set when non-empty; SelfFiled keeps only self-filed requests. Limit is applied
// after ordering, so callers that filter by visibility must pass zero and trim after that filter.
func (h *Hub) HumanQueue(f index.ListFilter) ([]model.Ticket, error) {
	f.Requests = true
	return h.index.ListTickets(f)
}

// copyHumanRank returns a fresh pointer to a rank value so callers never share storage with the input.
func copyHumanRank(r *int64) *int64 {
	if r == nil {
		return nil
	}
	v := *r
	return &v
}

// SearchTickets performs FTS5 search with structured filters.
func (h *Hub) SearchTickets(query string, f index.ListFilter) ([]model.SearchResult, error) {
	return h.index.SearchTickets(query, f)
}

// ListProjects returns sorted distinct project slugs (inbox + adopted projects).
func (h *Hub) ListProjects() ([]string, error) {
	return h.index.ListProjects()
}

// ListProjectSummaries returns metadata and live ticket counts for inbox + all adopted projects.
func (h *Hub) ListProjectSummaries() ([]model.ProjectSummary, error) {
	return h.index.ListProjectSummaries()
}

// CommentCounts returns a map of ticket_id -> comment count.
func (h *Hub) CommentCounts() (map[string]int, error) {
	return h.index.CommentCounts()
}

// CommentCountsForTickets returns comment counts for only the given ticket IDs.
func (h *Hub) CommentCountsForTickets(ids []string) (map[string]int, error) {
	return h.index.CommentCountsForTickets(ids)
}

// OutgoingCounts returns map[projectSlug][2]int{openCount, totalCount} for tickets filed by each project elsewhere.
func (h *Hub) OutgoingCounts() (map[string][2]int, error) {
	return h.index.OutgoingCounts()
}

// FlowStats returns station-concourse flow and health metrics (pass project="" for global, window="" for default "24h").
func (h *Hub) FlowStats(project, window string) (index.FlowStats, error) {
	return h.index.FlowStats(project, window)
}

// ExternalSummary returns high-level counts across all external boards for the quiet Concourse badge.
func (h *Hub) ExternalSummary() (model.ExternalSummary, error) {
	return h.index.ExternalSummary()
}

// ListAttention returns the persistent project-keyed attention queue for forProjects.
// Every slug in forProjects must be an adopted project (or "inbox") to prevent silent typos.
func (h *Hub) ListAttention(forProjects []string, includeResolved bool) ([]model.AttentionItem, error) {
	return h.ListAttentionWithBlockerFilter(forProjects, includeResolved, nil)
}

// DependencyEdgesUpstream returns upstream prerequisite edges for ids, capped at limit scanned rows
// (policy-unfiltered; callers must redact).
func (h *Hub) DependencyEdgesUpstream(ids []string, limit int) ([]index.IndexedDependencyEdge, bool, error) {
	return h.index.DependencyEdgesUpstream(ids, limit)
}

// DependencyEdgesForTickets returns the dependency edges whose dependent is one of ids (policy-unfiltered;
// callers must redact).
func (h *Hub) DependencyEdgesForTickets(ids []string) ([]index.IndexedDependencyEdge, error) {
	return h.index.DependencyEdgesForTickets(ids)
}

// AllDependenciesFulfilled reports whether every direct prerequisite of id is loaded and fulfilled
// (model.PrerequisitesFulfilled). It reads the complete indexed prerequisite set, never a visible
// subset, and any load failure answers false. Callers apply read gates only to the ticket itself.
func (h *Hub) AllDependenciesFulfilled(id string) bool {
	edges, err := h.DependencyEdgesForTickets([]string{id})
	if err != nil {
		return false
	}
	var prereqs []string
	for _, e := range edges {
		if e.TicketID == id {
			prereqs = append(prereqs, e.DependsOnID)
		}
	}
	if len(prereqs) == 0 {
		return true
	}
	loaded, err := h.TicketsByIDs(prereqs)
	if err != nil {
		return false
	}
	return model.PrerequisitesFulfilled(prereqs, loaded)
}

// TicketsByIDs returns the indexed tickets for ids keyed by canonical ID (policy-unfiltered).
func (h *Hub) TicketsByIDs(ids []string) (map[string]model.Ticket, error) {
	return h.index.TicketsByIDs(ids)
}

// ListAttentionWithBlockerFilter validates adopted projects, then computes attention with hidden
// blockers excluded via visibleBlocker (a nil func permits all).
func (h *Hub) ListAttentionWithBlockerFilter(forProjects []string, includeResolved bool, visibleBlocker func(string) bool) ([]model.AttentionItem, error) {
	res, err := h.ListAttentionWithOptions(forProjects, index.AttentionOptions{
		IncludeResolved: includeResolved,
		VisibleBlocker:  visibleBlocker,
	})
	if err != nil {
		return nil, err
	}
	return res.Items, nil
}

// ListAttentionWithOptions validates adopted projects, then computes attention with the given options.
func (h *Hub) ListAttentionWithOptions(forProjects []string, opts index.AttentionOptions) (index.AttentionListResult, error) {
	if len(forProjects) == 0 {
		return index.AttentionListResult{}, fmt.Errorf("at least one project is required")
	}
	var cleaned []string
	for _, raw := range forProjects {
		slug := strings.ToLower(strings.TrimSpace(raw))
		if slug == "" {
			continue
		}
		if slug != model.InboxProject {
			if _, err := h.store.GetProject(slug); err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return index.AttentionListResult{}, fmt.Errorf("%w: project %q is not adopted", store.ErrProjectNotAdopted, slug)
				}
				return index.AttentionListResult{}, err
			}
		}
		cleaned = append(cleaned, slug)
	}
	if len(cleaned) == 0 {
		return index.AttentionListResult{}, fmt.Errorf("at least one project is required")
	}
	if opts.Now.IsZero() {
		opts.Now = h.now()
	}
	return h.index.ListAttentionWithOptions(cleaned, opts)
}

// AckTicket records a monotonic acknowledgement watermark for actor's canonical project on ticket id.
func (h *Hub) AckTicket(id, actor, scopeProject string) (model.Ticket, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return model.Ticket{}, fmt.Errorf("actor is required")
	}
	existing, _, err := h.GetTicket(id, scopeProject)
	if err != nil {
		return model.Ticket{}, err
	}
	key := model.CanonicalProject(actor)
	if key == "" {
		key = actor
	}
	now := time.Now().UTC()
	if existing.UpdatedAt.After(now) {
		now = existing.UpdatedAt
	}
	updated, err := h.store.AckTicket(existing.ID, key, now)
	if err != nil {
		return model.Ticket{}, err
	}
	_, err = h.index.UpsertTicketAndEvent(updated, model.Event{
		Type:      "ticket.acked",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload:   map[string]any{"acked_by": key},
	}, "")
	if err != nil {
		return model.Ticket{}, fmt.Errorf("index ack after disk write (run reindex): %w", err)
	}
	h.cancelTicketWatchGrace(key, updated.ID)
	h.def.cancel(key, updated.ID)
	return updated, nil
}

// AckTicketRevisionResult is the outcome of a revision-bound acknowledgment.
type AckTicketRevisionResult struct {
	Ticket  model.Ticket
	Outcome model.RevisionOutcome
}

// AckTicketRevision acknowledges ticket id for actor's canonical project, bound to the revision
// token the reader saw. The store classifies the token under its lock; an invalid token writes
// nothing and returns an error wrapping model.ErrInvalidRevision.
func (h *Hub) AckTicketRevision(id, actor, scopeProject, token string) (AckTicketRevisionResult, error) {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return AckTicketRevisionResult{}, fmt.Errorf("actor is required")
	}
	existing, _, err := h.GetTicket(id, scopeProject)
	if err != nil {
		return AckTicketRevisionResult{}, err
	}
	key := model.CanonicalProject(actor)
	if key == "" {
		key = actor
	}
	updated, outcome, err := h.store.AckTicketRevision(existing.ID, key, token, h.now())
	if err != nil {
		return AckTicketRevisionResult{}, err
	}
	_, err = h.index.UpsertTicketAndEvent(updated, model.Event{
		Type:      "ticket.acked",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     actor,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload: map[string]any{
			"acked_by":           key,
			"revision":           token,
			"seen_comments":      updated.SeenComments[key],
			"changed_since_read": outcome == model.RevisionChanged,
		},
	}, "")
	if err != nil {
		return AckTicketRevisionResult{}, fmt.Errorf("index ack after disk write (run reindex): %w", err)
	}
	h.cancelTicketWatchGrace(key, updated.ID)
	h.def.cancel(key, updated.ID)
	return AckTicketRevisionResult{Ticket: updated, Outcome: outcome}, nil
}

// SearchProjectSummaries filters project summaries by query across slug, name, description, repo, keywords, and metadata.
func (h *Hub) SearchProjectSummaries(query string) ([]model.ProjectSummary, error) {
	return h.index.SearchProjectSummaries(query)
}

// AllowedKinds returns the permitted ticket kinds for project (project.yaml -> config.yaml -> defaults).
func (h *Hub) AllowedKinds(project string) []string {
	if p, err := h.store.GetProject(project); err == nil {
		return h.allowedKindsFor(p)
	}
	return h.Config().AllowedKinds(project)
}

func (h *Hub) allowedKindsFor(p model.Project) []string {
	kinds := h.Config().AllowedKinds(p.Slug)
	if len(p.Kinds) > 0 {
		kinds = p.Kinds
	}
	if ((p.GitHubSyncEnabled() && p.Sync.GitHub.PullRequests) || (h.Config() != nil && h.Config().GitHubSync.PullRequestsEnabled())) && !slices.Contains(kinds, "pr") {
		kinds = append(append([]string{}, kinds...), "pr")
	}
	return kinds
}

// AdoptProject registers a new project on disk and in SQLite, optionally pulling matching
// tickets from the inbox holding queue when FromInboxQuery is non-empty.
func (h *Hub) AdoptProject(in AdoptProjectInput) (model.Project, []model.Ticket, error) {
	if err := h.Config().ValidateProject(in.Slug); err != nil {
		return model.Project{}, nil, err
	}
	candidates, err := h.adoptionCandidates(in)
	if err != nil {
		return model.Project{}, nil, fmt.Errorf("search inbox for adoption: %w", err)
	}
	adopted, err := h.store.AdoptProject(model.Project{
		Slug:        in.Slug,
		Type:        strings.TrimSpace(in.Type),
		DisplayName: strings.TrimSpace(in.DisplayName),
		Description: strings.TrimSpace(in.Description),
		IDPrefix:    strings.TrimSpace(in.IDPrefix),
		Kinds:       dedupeStrings(in.Kinds),
		Repo:        strings.TrimSpace(in.Repo),
		Keywords:    dedupeStrings(in.Keywords),
		Topics:      in.Topics,
		Metadata:    cleanMetadataMap(in.Metadata),
	})
	if err != nil {
		return model.Project{}, nil, err
	}
	if err := h.index.UpsertProject(adopted); err != nil {
		return model.Project{}, nil, fmt.Errorf("index project after disk write (run reindex): %w", err)
	}
	epoch := h.index.Epoch()
	actor := strings.TrimSpace(in.Actor)
	if actor == "" {
		actor = "system:adopt"
	}
	h.publish(model.Event{
		Epoch:     epoch,
		Type:      "project.adopted",
		Project:   adopted.Slug,
		Actor:     actor,
		Timestamp: time.Now().UTC(),
		Payload:   map[string]any{"slug": adopted.Slug, "display_name": adopted.DisplayName},
	})

	var moved []model.Ticket
	if len(candidates) == 0 {
		return adopted, nil, nil
	}
	mention := adoptionMention(adopted.Slug)
	for _, candidate := range candidates {
		if !matchesAdoption(candidate, adopted, mention) {
			continue
		}
		id := candidate.ID
		oldID, tk, err := h.moveTicket(id, MoveTicketInput{TargetProject: adopted.Slug, Actor: actor}, func(t model.Ticket, p model.Project) bool {
			return t.ID == id && matchesAdoption(t, p, mention)
		})
		if err != nil {
			return adopted, moved, err
		}
		if oldID != "" {
			moved = append(moved, tk)
		}
	}
	return adopted, moved, nil
}

// UpdateProject mutates searchable metadata on an adopted project on disk and in SQLite.
func (h *Hub) UpdateProject(slug string, in UpdateProjectInput) (model.Project, error) {
	if strings.TrimSpace(in.Actor) == "" {
		return model.Project{}, fmt.Errorf("actor is required")
	}
	if in.ScopeProject != "" && slug != in.ScopeProject {
		return model.Project{}, store.ErrNotFound
	}
	updated, err := h.store.UpdateProject(slug, func(p *model.Project) error {
		if in.Type != nil && strings.TrimSpace(*in.Type) != "" {
			nextType := strings.ToLower(strings.TrimSpace(*in.Type))
			if !model.IsValidBoardType(nextType) {
				return fmt.Errorf("invalid board type %q", *in.Type)
			}
			p.Type = nextType
		}
		if in.DisplayName != nil {
			p.DisplayName = strings.TrimSpace(*in.DisplayName)
		}
		if in.Description != nil {
			p.Description = strings.TrimSpace(*in.Description)
		}
		if in.Repo != nil {
			p.Repo = strings.TrimSpace(*in.Repo)
		}
		if in.Kinds != nil {
			p.Kinds = dedupeStrings(in.Kinds)
		}
		if len(in.AddKeywords) > 0 {
			p.Keywords = dedupeStrings(append(p.Keywords, in.AddKeywords...))
		}
		if len(in.RemoveKeywords) > 0 {
			rm := map[string]bool{}
			for _, k := range in.RemoveKeywords {
				rm[strings.TrimSpace(k)] = true
			}
			var kept []string
			for _, k := range p.Keywords {
				if !rm[k] {
					kept = append(kept, k)
				}
			}
			p.Keywords = kept
		}
		if len(in.AddTopics) > 0 {
			addT, err := model.NormalizeTopics(in.AddTopics)
			if err != nil {
				return err
			}
			p.Topics = dedupeStrings(append(p.Topics, addT...))
		}
		if len(in.RemoveTopics) > 0 {
			rmT, err := model.NormalizeTopics(in.RemoveTopics)
			if err != nil {
				return err
			}
			rm := map[string]bool{}
			for _, topic := range rmT {
				rm[topic] = true
			}
			var kept []string
			for _, topic := range p.Topics {
				if !rm[topic] {
					kept = append(kept, topic)
				}
			}
			p.Topics = kept
		}
		if len(in.SetMetadata) > 0 {
			if p.Metadata == nil {
				p.Metadata = map[string]string{}
			}
			for k, v := range in.SetMetadata {
				k = strings.TrimSpace(k)
				if k != "" {
					p.Metadata[k] = strings.TrimSpace(v)
				}
			}
		}
		if len(in.RemoveMetadata) > 0 && p.Metadata != nil {
			for _, k := range in.RemoveMetadata {
				delete(p.Metadata, strings.TrimSpace(k))
			}
		}
		return nil
	})
	if err != nil {
		return model.Project{}, err
	}
	if err := h.index.UpsertProject(updated); err != nil {
		return model.Project{}, fmt.Errorf("index updated project after disk write (run reindex): %w", err)
	}
	epoch := h.index.Epoch()
	h.publish(model.Event{
		Epoch:     epoch,
		Type:      "project.updated",
		Project:   updated.Slug,
		Actor:     strings.TrimSpace(in.Actor),
		Timestamp: time.Now().UTC(),
		Payload:   map[string]any{"slug": updated.Slug, "display_name": updated.DisplayName},
	})
	return updated, nil
}

func cleanMetadataMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		k = strings.TrimSpace(k)
		if k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MoveTicket moves a ticket to another adopted project, reassigning its ID, preserving the old ID
// in aliases, updating SQLite + FTS5, and publishing a ticket.moved event.
func (h *Hub) MoveTicket(id string, in MoveTicketInput) (string, model.Ticket, error) {
	return h.moveTicket(id, in, nil)
}

func (h *Hub) moveTicket(id string, in MoveTicketInput, allow func(model.Ticket, model.Project) bool) (string, model.Ticket, error) {
	if strings.TrimSpace(in.Actor) == "" {
		return "", model.Ticket{}, fmt.Errorf("actor is required")
	}
	if err := h.Config().ValidateProject(in.TargetProject); err != nil {
		return "", model.Ticket{}, err
	}
	if in.ScopeProject != "" && in.TargetProject != in.ScopeProject {
		return "", model.Ticket{}, store.ErrNotFound
	}
	existing, _, err := h.GetTicket(id, in.ScopeProject)
	if err != nil {
		return "", model.Ticket{}, err
	}
	oldProject := existing.Project
	oldID, moved, comments, err := h.store.MoveTicketIf(existing.ID, in.TargetProject, allow)
	if err != nil {
		return "", model.Ticket{}, err
	}
	if oldID == "" || oldProject == moved.Project {
		return oldID, moved, nil
	}

	_, err = h.index.MoveTicketAndEvent(oldID, moved, comments, model.Event{
		Type:      "ticket.moved",
		Project:   moved.Project,
		TicketID:  moved.ID,
		DisplayID: moved.DisplayID(),
		Status:    moved.Status,
		Kind:      moved.Kind,
		Actor:     in.Actor,
		Watchers:  moved.Watchers,
		Topics:    moved.Topics,
		Payload: map[string]any{
			"from_id":      oldID,
			"to_id":        moved.ID,
			"from_project": oldProject,
			"to_project":   moved.Project,
		},
	})
	if err != nil {
		return "", model.Ticket{}, fmt.Errorf("index moved ticket after disk write (run reindex): %w", err)
	}
	h.def.cancelTicket(oldID)
	h.def.cancelTicket(moved.ID)
	return oldID, moved, nil
}

// Reindex rebuilds SQLite + FTS5 from canonical Markdown files and project.yaml on disk.
func (h *Hub) Reindex() (string, int, error) {
	projects, err := h.store.ListProjects()
	if err != nil {
		return "", 0, err
	}
	bundles, err := h.store.LoadAll()
	if err != nil {
		return "", 0, err
	}
	epoch, count, err := h.index.Rebuild(projects, bundles)
	if err != nil {
		return "", 0, err
	}
	h.def.clear()
	actions, err := h.store.ListPRActions("", "")
	if err != nil {
		return "", 0, err
	}
	if err := h.index.RebuildPRActions(actions); err != nil {
		return "", 0, err
	}
	for _, p := range projects {
		if rsnap, err := h.store.LoadRoadmapSnapshot(p.Slug); err == nil {
			if uerr := h.index.UpsertRoadmapSnapshot(rsnap); uerr != nil {
				return "", 0, uerr
			}
			if berr := h.index.RecoverRoadmapBindings(p.Slug); berr != nil {
				return "", 0, berr
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return "", 0, err
		}
		if dsnap, err := h.store.LoadDocsSnapshot(p.Slug); err == nil {
			if uerr := h.index.UpsertDocsSnapshot(dsnap); uerr != nil {
				return "", 0, uerr
			}
		} else if !errors.Is(err, store.ErrNotFound) {
			return "", 0, err
		}
	}
	return epoch, count, nil
}

// NotifyExternalChange reindexes from canonical disk files and broadcasts a
// synthetic change event so read-only Web UI previews live-reload via SSE.
func (h *Hub) NotifyExternalChange() (int, error) {
	epoch, count, err := h.Reindex()
	if err != nil {
		return 0, err
	}
	h.publish(model.Event{
		Epoch:     epoch,
		Type:      "store.reindexed",
		Timestamp: time.Now().UTC(),
		Payload:   map[string]any{"tickets": count},
	})
	return count, nil
}

// Subscription represents a gapless catch-up + live SSE stream subscription.
type Subscription struct {
	Replay         []model.Event
	ResyncRequired bool
	Epoch          string
	HeadSeq        int64
	Live           <-chan model.Event
	Cancel         func()
}

// Subscribe performs gapless catch-up: subscribes to pub/sub first, then queries SQLite events.
// Live delivers events one at a time; a published group (such as a composite update's
// batch) arrives as consecutive events in seq order.
func (h *Hub) Subscribe(ctx context.Context, f index.EventFilter, sinceEpoch string, sinceSeq int64, hasSince bool) (*Subscription, error) {
	gs, err := h.SubscribeGroups(ctx, f, sinceEpoch, sinceSeq, hasSince)
	if err != nil {
		return nil, err
	}
	outCh := make(chan model.Event, 64)
	stop := make(chan struct{})
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			close(stop)
			gs.Cancel()
		})
	}
	go func() {
		defer close(outCh)
		for g := range gs.Live {
			for _, ev := range g {
				select {
				case outCh <- ev:
				case <-ctx.Done():
					return
				case <-stop:
					return
				}
			}
		}
	}()
	return &Subscription{
		Replay:         gs.Replay,
		ResyncRequired: gs.ResyncRequired,
		Epoch:          gs.Epoch,
		HeadSeq:        gs.HeadSeq,
		Live:           outCh,
		Cancel:         cancel,
	}, nil
}

// GroupSubscription is a Subscription whose live channel carries published groups:
// every ordinary event is a one-event group, and a composite update's batch is one
// group. Empty groups (every event filtered out) are never sent.
type GroupSubscription struct {
	Replay         []model.Event
	ResyncRequired bool
	Epoch          string
	HeadSeq        int64
	Live           <-chan []model.Event
	Cancel         func()
}

// SubscribeGroups is Subscribe for writers that need to see batch boundaries. It
// reads the epoch, head seq, and replay under one hold of the index event lock.
func (h *Hub) SubscribeGroups(ctx context.Context, f index.EventFilter, sinceEpoch string, sinceSeq int64, hasSince bool) (*GroupSubscription, error) {
	if len(f.ForProjects) > 0 {
		if subTopics, err := h.index.SubscribedTopics(f.ForProjects); err == nil && len(subTopics) > 0 {
			f.ForTopics = dedupeStrings(append(f.ForTopics, subTopics...))
		}
	}
	h.busMu.RLock()
	if h.closed {
		h.busMu.RUnlock()
		return nil, ErrHubClosed
	}
	rawCh := h.bus.Sub(eventTopic)
	h.busMu.RUnlock()
	outCh := make(chan []model.Event, 64)

	var replay []model.Event
	resyncRequired := false
	maxReplayedSeq := sinceSeq

	snap, err := h.index.ReadEventSnapshot(func(snap index.EventSnapshot, eventsSince func(int64, index.EventFilter) ([]model.Event, error)) error {
		if !hasSince {
			return nil
		}
		if sinceEpoch != "" && sinceEpoch != snap.Epoch {
			resyncRequired = true
			maxReplayedSeq = snap.HeadSeq
			return nil
		}
		if sinceEpoch == "" && sinceSeq > snap.HeadSeq {
			// Bare cursor beyond the current head: the hub was rebuilt/restarted into a
			// new epoch, so replay from 0 instead of silently dropping events 1..sinceSeq.
			resyncRequired = true
			sinceSeq = 0
			maxReplayedSeq = 0
		}
		var err error
		replay, err = eventsSince(sinceSeq, f)
		if err != nil {
			return err
		}
		for _, ev := range replay {
			if ev.Seq > maxReplayedSeq {
				maxReplayedSeq = ev.Seq
			}
		}
		return nil
	})
	if err != nil {
		h.unsubBus(rawCh)
		return nil, err
	}
	curEpoch := snap.Epoch

	done := make(chan struct{})
	go func() {
		defer close(outCh)
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case group, ok := <-rawCh:
				if !ok {
					return
				}
				var kept []model.Event
				for _, ev := range group {
					if hasSince && ev.Epoch == curEpoch && ev.Seq <= maxReplayedSeq {
						continue
					}
					if !f.Matches(ev) || h.TicketWatchSuppresses(f, ev) {
						continue
					}
					kept = append(kept, ev)
				}
				if len(kept) == 0 {
					continue
				}
				select {
				case outCh <- kept:
				case <-ctx.Done():
					return
				case <-done:
					return
				}
			}
		}
	}()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			close(done)
			h.unsubBus(rawCh)
		})
	}

	return &GroupSubscription{
		Replay:         replay,
		ResyncRequired: resyncRequired,
		Epoch:          curEpoch,
		HeadSeq:        snap.HeadSeq,
		Live:           outCh,
		Cancel:         cancel,
	}, nil
}

// ListCommentsForTickets batch-loads chronological comments for the given ticket IDs.
func (h *Hub) ListCommentsForTickets(ticketIDs []string) (map[string][]model.Comment, error) {
	return h.index.ListCommentsForTickets(ticketIDs)
}

// ActiveSurveyCount returns the number of active targeted surveys on managed boards.
func (h *Hub) ActiveSurveyCount() (int, error) {
	return h.index.ActiveSurveyCount()
}

// ListSurveys returns targeted survey tickets optionally filtered by status.
func (h *Hub) ListSurveys(statuses []string, limit int) ([]model.Ticket, error) {
	return h.index.ListSurveys(statuses, limit)
}

// ListSurveyFollowups returns tickets whose context.survey references surveyID (or any of its aliases).
func (h *Hub) ListSurveyFollowups(surveyID string) ([]model.Ticket, error) {
	return h.index.ListSurveyFollowups(surveyID)
}

// UpstreamTicket validates opt-in config, siding eligibility, and target repository,
// creates a GitHub issue via the injected IssueCreator, and atomically records
// external_ref, status: "upstreamed", and a [PUBLIC · PUBLISHED] audit comment in
// canonical Markdown before updating SQLite and publishing SSE events.
func (h *Hub) UpstreamTicket(ctx context.Context, ticketID string, in UpstreamTicketInput) (model.Ticket, model.Comment, error) {
	cfg := h.Config()
	if cfg == nil || (!cfg.GitHubUpstream.Enabled && len(cfg.GitHubUpstream.Sidings) == 0) {
		return model.Ticket{}, model.Comment{}, ErrUpstreamDisabled
	}
	approvedBy := strings.TrimSpace(in.ApprovedBy)
	if approvedBy == "" {
		return model.Ticket{}, model.Comment{}, errors.New("approved_by is required")
	}

	existing, _, err := h.GetTicket(ticketID, in.ScopeProject)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	lockKey := "upstream:" + existing.ID
	if !h.tryAcquireOutboxLock(lockKey) {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: %s is already in flight", ErrUpstreamConflict, existing.ID)
	}
	defer h.releaseOutboxLock(lockKey)

	existing, _, err = h.GetTicket(existing.ID, in.ScopeProject)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	oldStatus := existing.Status
	oldReq := existing.Request
	if existing.ExternalRef != nil {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: ticket %s already linked to %s", ErrUpstreamConflict, existing.ID, existing.ExternalRef.Key)
	}

	proj, err := h.store.GetProject(existing.Project)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}
	if !cfg.GitHubUpstream.IsSidingEnabled(existing.Project) {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: github_upstream is not enabled for siding %q", ErrUpstreamDisabled, existing.Project)
	}
	if existing.Project == SelfFeedbackProject && !cfg.GitHubUpstream.EffectiveAllowSelfFeedback() {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: self-feedback upstreaming is disabled", ErrUpstreamNotEligible)
	}
	if proj.EffectiveType() != model.BoardTypeExternal && existing.Project != SelfFeedbackProject {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("%w: project %q is a %s board, not a siding", ErrUpstreamNotEligible, proj.Slug, proj.EffectiveType())
	}

	repo := strings.TrimSpace(in.Repo)
	if repo == "" {
		repo = strings.TrimSpace(proj.Repo)
	}
	if repo == "" {
		return model.Ticket{}, model.Comment{}, errors.New("target repository (owner/repo) is required")
	}
	if norm := model.NormalizeGitHubRepo(repo); norm != "" {
		repo = norm
	}
	if !upstreamRepoRe.MatchString(repo) {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("invalid target repository %q (want owner/repo)", repo)
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = strings.TrimSpace(existing.Title)
	}
	if title == "" {
		return model.Ticket{}, model.Comment{}, errors.New("issue title cannot be empty")
	}
	body := in.Body
	if strings.TrimSpace(body) == "" {
		body = existing.Body
	}

	creator := h.issueCreatorOrNil()
	if creator == nil {
		return model.Ticket{}, model.Comment{}, errors.New("outbound issue creator is not configured")
	}

	if ctx == nil {
		ctx = context.Background()
	}
	pubCtx, cancel := context.WithTimeout(ctx, outboxPublishTimeout)
	defer cancel()

	res, err := creator.CreateIssue(pubCtx, repo, title, body)
	if err != nil {
		return model.Ticket{}, model.Comment{}, fmt.Errorf("create upstream issue: %w", err)
	}
	key := strings.TrimSpace(res.Key)
	if key == "" && res.Number > 0 {
		key = fmt.Sprintf("%s#%d", repo, res.Number)
	}
	ref := &model.ExternalRef{
		Adapter: "github",
		Kind:    "issue",
		Key:     key,
		URL:     strings.TrimSpace(res.URL),
		State:   "open",
	}

	if _, err := h.store.UpdateTicket(existing.ID, func(t *model.Ticket) error {
		if t.ExternalRef != nil {
			return ErrUpstreamConflict
		}
		t.ExternalRef = ref
		t.Status = "upstreamed"
		return nil
	}); err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	auditBody := fmt.Sprintf("[PUBLIC · PUBLISHED] Upstreamed to GitHub issue %s (%s) by %s.", ref.Key, ref.URL, approvedBy)
	updated, auditComment, err := h.store.AddCommentRecord(existing.ID, model.Comment{
		Author:        approvedBy,
		Body:          auditBody,
		Visibility:    model.VisibilityPublic,
		ExternalState: model.ExternalStatePublished,
		ExternalURL:   ref.URL,
		ApprovedBy:    approvedBy,
	}, false, nil)
	if err != nil {
		return model.Ticket{}, model.Comment{}, err
	}

	_, err = h.index.AddCommentAndEvent(updated, auditComment, model.Event{
		Type:      "ticket.upstreamed",
		Project:   updated.Project,
		TicketID:  updated.ID,
		DisplayID: updated.DisplayID(),
		Status:    updated.Status,
		Kind:      updated.Kind,
		Actor:     approvedBy,
		Watchers:  updated.Watchers,
		Topics:    updated.Topics,
		Payload: map[string]any{
			"external_adapter": ref.Adapter,
			"external_kind":    ref.Kind,
			"external_key":     ref.Key,
			"external_url":     ref.URL,
			"approved_by":      approvedBy,
			"comment_id":       auditComment.ID,
		},
	}, "")
	if err != nil {
		return updated, auditComment, fmt.Errorf("index upstreamed ticket after disk write (run reindex): %w", err)
	}
	if updated.Status != oldStatus {
		payload := map[string]any{"from": oldStatus, "to": updated.Status}
		h.enrichStatusChangePayload(payload, updated, oldStatus, oldReq)
		_, _ = h.index.AppendEvent(model.Event{
			Type:           "ticket.status_changed",
			Project:        updated.Project,
			TicketID:       updated.ID,
			DisplayID:      updated.DisplayID(),
			Status:         updated.Status,
			Kind:           updated.Kind,
			Actor:          approvedBy,
			LifecycleState: updated.LifecycleState,
			Watchers:       updated.Watchers,
			Topics:         updated.Topics,
			Payload:        payload,
		})
		h.notifyDependentsFulfillmentChanged(updated, model.StatusFulfillment(oldStatus, oldReq), model.DependencyFulfillment(updated), approvedBy)
	}
	return updated, auditComment, nil
}

func dedupeStrings(in []string) []string {
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || slices.Contains(out, s) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// ResolveTicketVisibility returns the visibility tier and audience tags that
// govern reads of t. Roadmap tickets use their roadmap entry (or the docs path
// rule) and every other ticket uses its project's effective visibility. Any
// failure to resolve fails closed to private.
func (h *Hub) ResolveTicketVisibility(t model.Ticket) (string, []string) {
	proj, err := h.store.GetProject(t.Project)
	if err != nil {
		return model.VisibilityPrivate, nil
	}
	if t.Kind != model.KindRoadmap || strings.TrimSpace(t.SourceRef) == "" {
		return proj.EffectiveVisibility(), nil
	}
	if entry, err := h.index.GetRoadmapEntry(t.Project, t.SourceRef); err == nil {
		return model.NormalizeVisibility(entry.Visibility), slices.Clone(entry.AudienceTags)
	}
	if proj.Docs == nil {
		return model.VisibilityPrivate, nil
	}
	path := t.SourceRef
	if i := strings.Index(path, "#"); i >= 0 {
		path = path[:i]
	}
	if strings.TrimSpace(path) == "" {
		path = proj.Docs.Roadmap
	}
	vis, tags := proj.Docs.EffectiveVisibilityForPath(path)
	return model.NormalizeVisibility(vis), tags
}

// OutgoingCountsForProjects is OutgoingCounts restricted to allowed projects
// (both reporter and target). A nil allowlist means no restriction.
func (h *Hub) OutgoingCountsForProjects(allowed []string) (map[string][2]int, error) {
	return h.index.OutgoingCountsForProjects(allowed)
}

// FlowStatsForProjects returns flow metrics restricted to allowed projects. An
// explicit project outside allowed yields empty stats.
func (h *Hub) FlowStatsForProjects(project string, allowed []string, window string) (index.FlowStats, error) {
	return h.index.FlowStatsForProjects(project, allowed, window)
}

// ExternalSummaryForProjects counts external boards restricted to allowed projects.
func (h *Hub) ExternalSummaryForProjects(allowed []string) (model.ExternalSummary, error) {
	return h.index.ExternalSummaryForProjects(allowed)
}

// ActiveSurveyCountForProjects counts active surveys in allowed projects.
func (h *Hub) ActiveSurveyCountForProjects(allowed []string) (int, error) {
	return h.index.ActiveSurveyCountForProjects(allowed)
}

// ListSurveysForProjects lists surveys in allowed projects, filtered before LIMIT.
func (h *Hub) ListSurveysForProjects(statuses []string, allowed []string, limit int) ([]model.Ticket, error) {
	return h.index.ListSurveysForProjects(statuses, allowed, limit)
}

// ListSurveyFollowupsForProjects lists survey followups in allowed projects.
func (h *Hub) ListSurveyFollowupsForProjects(surveyID string, allowed []string) ([]model.Ticket, error) {
	return h.index.ListSurveyFollowupsForProjects(surveyID, allowed)
}

// ListOutboxCommentsForProjects lists outbox comments on tickets in allowed projects.
func (h *Hub) ListOutboxCommentsForProjects(scopeProject string, allowed []string) ([]model.Comment, error) {
	return h.index.ListOutboxCommentsForProjects(scopeProject, allowed)
}
