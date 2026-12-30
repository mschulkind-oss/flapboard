package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// ErrPublicRoadmapNotEnabled is returned when public roadmap retrieval is not opted in for a project.
var ErrPublicRoadmapNotEnabled = errors.New("public roadmap retrieval is not enabled")

// PublicRoadmapFetchRequest identifies one file in a public GitHub repository.
// ETag, when non-empty, is sent as If-None-Match.
type PublicRoadmapFetchRequest struct {
	Repo string
	Path string
	Ref  string
	ETag string
}

// PublicRoadmapFetchResult is the outcome of one unauthenticated public fetch.
type PublicRoadmapFetchResult struct {
	NotModified bool
	Content     []byte
	Revision    string
	ETag        string
	SourceURL   string
}

// PublicRoadmapFetcher retrieves a roadmap file from a public source without credentials.
type PublicRoadmapFetcher interface {
	Fetch(ctx context.Context, req PublicRoadmapFetchRequest) (PublicRoadmapFetchResult, error)
}

const (
	defaultGitHubAPIBaseURL   = "https://api.github.com"
	publicRoadmapTimeout      = 30 * time.Second
	publicRoadmapMaxRedirects = 3
	// publicRoadmapMaxResponseBytes bounds the raw JSON body read from the Contents API.
	publicRoadmapMaxResponseBytes = 2 * model.MaxSnapshotBytes
)

// HTTPPublicRoadmapFetcher fetches roadmap files through the unauthenticated GitHub Contents API.
// It never sends credentials and never invokes gh. The zero value uses api.github.com and a
// redirect-guarded 30s client.
type HTTPPublicRoadmapFetcher struct {
	APIBaseURL string
	Client     *http.Client
}

// publicRoadmapRedirectGuard allows at most publicRoadmapMaxRedirects redirects to the same host
// over http or https, and strips credential-bearing headers from every followed request.
func publicRoadmapRedirectGuard(req *http.Request, via []*http.Request) error {
	if len(via) == 0 {
		return nil
	}
	if len(via) > publicRoadmapMaxRedirects {
		return fmt.Errorf("public source redirected too many times")
	}
	origin := via[0].URL
	if !strings.EqualFold(req.URL.Host, origin.Host) {
		return fmt.Errorf("public source redirected to a different host")
	}
	if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
		return fmt.Errorf("public source redirected to an unsupported scheme")
	}
	if req.URL.User != nil {
		return fmt.Errorf("public source redirected to a URL with user information")
	}
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	req.Header.Del("Proxy-Authorization")
	return nil
}

// httpClient builds the client used for one fetch. The fetcher owns its transport outright: an
// injected Transport, Jar, or TLS configuration could attach credentials after the redirect guard
// runs (including on the initial request), so only Client.Timeout is honored from the injected client.
func (f *HTTPPublicRoadmapFetcher) httpClient() *http.Client {
	timeout := publicRoadmapTimeout
	if f.Client != nil && f.Client.Timeout > 0 {
		timeout = f.Client.Timeout
	}
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: publicRoadmapRedirectGuard,
		Transport:     publicRoadmapTransport(),
	}
}

// publicRoadmapTransport returns a fresh transport with no proxy, no cookies, no client
// certificates, and no shared state. It never honors HTTP(S)_PROXY, so no Proxy-Authorization
// can be sent, and it is not cloned from any global or injected transport.
func publicRoadmapTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: publicRoadmapTimeout, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: publicRoadmapTimeout,
	}
}

func (f *HTTPPublicRoadmapFetcher) apiBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(f.APIBaseURL), "/")
	if base == "" {
		return defaultGitHubAPIBaseURL
	}
	return base
}

// githubBlobURL synthesizes the human-facing blob URL for a file on github.com.
func githubBlobURL(repo, path, ref string) string {
	if strings.TrimSpace(ref) == "" {
		ref = "HEAD"
	}
	return "https://github.com/" + repo + "/blob/" + escapePathSegments(ref) + "/" + escapePathSegments(strings.Trim(path, "/"))
}

// escapePathSegments escapes each "/"-separated segment with url.PathEscape, keeping the separators.
func escapePathSegments(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// validPublicHTMLURL reports whether raw is a plain http(s) URL without embedded credentials.
func validPublicHTMLURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	return u.User == nil && u.Host != ""
}

// Fetch issues one unauthenticated GET for the file and returns its decoded content.
func (f *HTTPPublicRoadmapFetcher) Fetch(ctx context.Context, req PublicRoadmapFetchRequest) (PublicRoadmapFetchResult, error) {
	repo := model.NormalizeGitHubRepo(req.Repo)
	if repo == "" {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source is not a GitHub owner/repo")
	}
	path := strings.Trim(strings.TrimSpace(req.Path), "/")
	if path == "" {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source path is empty")
	}
	base := f.apiBaseURL()
	parsedBase, err := url.Parse(base)
	if err != nil || (parsedBase.Scheme != "http" && parsedBase.Scheme != "https") || parsedBase.Host == "" || parsedBase.User != nil {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source API base URL is invalid")
	}

	endpoint := base + "/repos/" + repo + "/contents/" + escapePathSegments(path)
	ref := strings.TrimSpace(req.Ref)
	if ref != "" {
		endpoint += "?ref=" + url.QueryEscape(ref)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source request could not be built")
	}
	httpReq.Header.Set("Accept", "application/vnd.github+json")
	httpReq.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	httpReq.Header.Set("User-Agent", "flapboard")
	if req.ETag != "" {
		httpReq.Header.Set("If-None-Match", req.ETag)
	}

	client := f.httpClient()
	defer client.CloseIdleConnections()
	resp, err := client.Do(httpReq)
	if err != nil {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source request failed")
	}
	defer func() { _ = resp.Body.Close() }()

	switch {
	case resp.StatusCode == http.StatusOK:
		return decodePublicRoadmapContents(resp, repo, path, ref, base)
	case resp.StatusCode == http.StatusNotModified:
		if req.ETag == "" {
			return PublicRoadmapFetchResult{}, fmt.Errorf("public source returned HTTP 304 without If-None-Match")
		}
		return PublicRoadmapFetchResult{NotModified: true, ETag: resp.Header.Get("ETag")}, nil
	case resp.StatusCode == http.StatusNotFound:
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source unavailable or private (HTTP 404)")
	case resp.StatusCode == http.StatusTooManyRequests,
		(resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) &&
			(resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""):
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source rate-limited (HTTP %d)", resp.StatusCode)
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source denied unauthenticated access (HTTP %d)", resp.StatusCode)
	default:
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source returned HTTP %d", resp.StatusCode)
	}
}

// publicRoadmapContentsResponse is the subset of the Contents API file object flapboard consumes.
type publicRoadmapContentsResponse struct {
	Type     string `json:"type"`
	Encoding string `json:"encoding"`
	Content  string `json:"content"`
	SHA      string `json:"sha"`
	HTMLURL  string `json:"html_url"`
}

func decodePublicRoadmapContents(resp *http.Response, repo, path, ref, base string) (PublicRoadmapFetchResult, error) {
	raw, err := io.ReadAll(io.LimitReader(resp.Body, publicRoadmapMaxResponseBytes+1))
	if err != nil {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source response could not be read")
	}
	if len(raw) > publicRoadmapMaxResponseBytes {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source response exceeds size limit")
	}
	var body publicRoadmapContentsResponse
	if err := json.Unmarshal(raw, &body); err != nil {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source returned invalid JSON")
	}
	if body.Type != "file" {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source path is not a file")
	}
	if body.Encoding != "base64" {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source encoding is not base64")
	}
	sha := strings.TrimSpace(body.SHA)
	if sha == "" {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source response has no revision")
	}
	clean := strings.NewReplacer("\n", "", "\r", "").Replace(body.Content)
	content, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source content is not valid base64")
	}
	if len(content) > model.MaxSnapshotBytes {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source file exceeds %d bytes", model.MaxSnapshotBytes)
	}
	sourceURL := strings.TrimSpace(body.HTMLURL)
	if sourceURL == "" {
		if base == defaultGitHubAPIBaseURL {
			sourceURL = githubBlobURL(repo, path, ref)
		}
	} else if !validPublicHTMLURL(sourceURL) {
		return PublicRoadmapFetchResult{}, fmt.Errorf("public source returned an invalid html_url")
	}
	return PublicRoadmapFetchResult{
		Content:   content,
		Revision:  sha,
		ETag:      resp.Header.Get("ETag"),
		SourceURL: sourceURL,
	}, nil
}

// publicRoadmapCacheEntry is the in-memory conditional-request state for one project.
type publicRoadmapCacheEntry struct {
	source      string
	path        string
	ref         string
	etag        string
	revision    string
	sourceURL   string
	contentHash string
}

// SetPublicRoadmapFetcher replaces the public roadmap fetcher. A nil fetcher restores the default HTTP fetcher.
func (h *Hub) SetPublicRoadmapFetcher(f PublicRoadmapFetcher) {
	h.publicRoadmapMu.Lock()
	defer h.publicRoadmapMu.Unlock()
	h.publicRoadmapFetcher = f
}

func (h *Hub) publicRoadmapFetcherOrDefault() PublicRoadmapFetcher {
	h.publicRoadmapMu.Lock()
	defer h.publicRoadmapMu.Unlock()
	if h.publicRoadmapFetcher == nil {
		return &HTTPPublicRoadmapFetcher{}
	}
	return h.publicRoadmapFetcher
}

// publicRoadmapCacheGet returns the cached conditional-request state for a project.
func (h *Hub) publicRoadmapCacheGet(project string) (publicRoadmapCacheEntry, bool) {
	h.publicRoadmapMu.Lock()
	defer h.publicRoadmapMu.Unlock()
	e, ok := h.publicRoadmapCache[project]
	return e, ok
}

// publicRoadmapCacheSet stores the conditional-request state for a project.
func (h *Hub) publicRoadmapCacheSet(project string, e publicRoadmapCacheEntry) {
	h.publicRoadmapMu.Lock()
	defer h.publicRoadmapMu.Unlock()
	if h.publicRoadmapCache == nil {
		h.publicRoadmapCache = map[string]publicRoadmapCacheEntry{}
	}
	h.publicRoadmapCache[project] = e
}

// publicRoadmapCacheClear drops the conditional-request state for a project.
func (h *Hub) publicRoadmapCacheClear(project string) {
	h.publicRoadmapMu.Lock()
	defer h.publicRoadmapMu.Unlock()
	delete(h.publicRoadmapCache, project)
}

// PublicRoadmapStatus is the read-side view of one project's public roadmap. Verified is true only
// for the exact current snapshot and the configured (source, path, ref) tuple. Withdrawn is true
// whenever the public roadmap must not be served.
type PublicRoadmapStatus struct {
	Configured      bool
	Enabled         bool
	RetrieveEnabled bool
	PublicRetrieved bool
	Verified        bool
	Withdrawn       bool
	// Effective is the record a caller should show: a failed or unreadable record, the verified
	// record, or an unverified placeholder for opted-in projects. Nil for legacy projects.
	Effective *model.RoadmapVerificationRecord
	// Raw is the persisted source verification record, nil when none is readable.
	Raw *model.RoadmapVerificationRecord
	// RawSuperseded is set when Raw says verified but no longer matches the current state.
	RawSuperseded bool
}

// SourceVerification returns the persisted source verification record for project. A missing
// record returns (nil, nil).
func (h *Hub) SourceVerification(project string) (*model.RoadmapVerificationRecord, error) {
	return h.store.LoadSourceVerification(project)
}

// PublicRoadmapRetrieveEnabled reports whether checkout-free retrieval is opted in for project.
func (h *Hub) PublicRoadmapRetrieveEnabled(project string) bool {
	sharing, err := h.ProjectSharing(project)
	return err == nil && sharing.PublicRoadmapRetrieveEnabled()
}

// publicRoadmapRef resolves the configured ref: public_roadmap.ref, then the project's
// default_branch from the hub config, then empty.
func (h *Hub) publicRoadmapRef(sharing *model.SharingConfig, project string) string {
	if sharing != nil && sharing.PublicRoadmap != nil {
		if ref := strings.TrimSpace(sharing.PublicRoadmap.Ref); ref != "" {
			return ref
		}
	}
	if cfg := h.Config(); cfg != nil {
		return strings.TrimSpace(cfg.Projects[project].DefaultBranch)
	}
	return ""
}

// PublicRoadmapState evaluates project's public roadmap from sharing.yaml, the canonical snapshot,
// the index hash, and roadmap.verification.json. Any unreadable input fails closed.
func (h *Hub) PublicRoadmapState(project string) PublicRoadmapStatus {
	var out PublicRoadmapStatus
	proj, projErr := h.store.GetProject(project)
	sharing, sharingErr := h.ProjectSharing(project)
	if sharingErr != nil {
		sharing = nil
	}
	out.Configured = sharing != nil && sharing.PublicRoadmap != nil
	out.Enabled = projErr == nil && sharing.PublicRoadmapEnabled()
	out.RetrieveEnabled = out.Enabled && sharing.PublicRoadmapRetrieveEnabled()

	snap, snapErr := h.store.LoadRoadmapSnapshot(project)
	curHash, _, idxErr := h.index.GetSnapshotHash(project, "roadmap")
	out.PublicRetrieved = snapErr == nil && snap.PublicRetrieved

	rec, recErr := h.store.LoadSourceVerification(project)
	recOK := recErr == nil && rec != nil
	if recErr == nil {
		out.Raw = rec
	}

	source, sourceInvalid := sharing.EffectiveRoadmapSource(proj.Repo)
	roadmapPath, pathInvalid := sharing.EffectivePublicRoadmapPath(proj.Docs)
	ref := h.publicRoadmapRef(sharing, project)

	out.Verified = projErr == nil && out.Enabled && recOK && rec.Status == model.VerificationVerified &&
		snapErr == nil && idxErr == nil && curHash != "" && snap.ContentHash == curHash &&
		rec.ContentHash != "" && rec.ContentHash == curHash &&
		!sourceInvalid && !pathInvalid &&
		rec.SourceRepo == source && rec.SourcePath == roadmapPath && rec.SourceRef == ref
	if out.Verified && out.RetrieveEnabled {
		out.Verified = out.PublicRetrieved && source != "" && model.NormalizeGitHubRepo(source) != "" &&
			rec.SourceRevision != "" && rec.SourceURL != ""
	}

	managed := recOK && rec.PublicManaged
	out.Withdrawn = (out.Enabled && !out.Verified) ||
		(out.Configured && !out.Enabled) ||
		((out.PublicRetrieved || managed) && !out.Enabled) ||
		recErr != nil ||
		(recOK && rec.Status == model.VerificationFailed) ||
		(snapErr != nil && !errors.Is(snapErr, store.ErrNotFound))

	switch {
	case recErr != nil:
		out.Effective = &model.RoadmapVerificationRecord{Status: model.VerificationFailed, Reason: "verification record unreadable"}
	case recOK && rec.Status == model.VerificationFailed:
		cp := *rec
		out.Effective = &cp
	case out.Verified:
		cp := *rec
		out.Effective = &cp
	case out.Enabled || out.Configured || out.PublicRetrieved || managed:
		out.Effective = &model.RoadmapVerificationRecord{Status: "unverified"}
	}

	out.RawSuperseded = recOK && rec.Status == model.VerificationVerified && !out.Verified &&
		(out.Enabled || out.Configured || out.PublicRetrieved || rec.PublicManaged ||
			(rec.ContentHash != "" && rec.ContentHash != curHash))
	return out
}

// RetrievePublicRoadmapResult reports one public roadmap retrieval. Verification is the persisted
// source verification record after the attempt, and NoOp is set when the snapshot was unchanged.
type RetrievePublicRoadmapResult struct {
	Project      string
	ContentHash  string
	NoOp         bool
	SyncedAt     time.Time
	Verification model.RoadmapVerificationRecord
}

// publicRoadmapTuple is one resolved (source, path, ref) binding for public retrieval.
type publicRoadmapTuple struct {
	source string
	repo   string
	path   string
	ref    string
}

// publicRoadmapFlight is one in-progress RetrievePublicRoadmap call that concurrent callers share.
type publicRoadmapFlight struct {
	done chan struct{}
	res  RetrievePublicRoadmapResult
	err  error
}

// publicRoadmapSingleflight runs fn once per project at a time. Concurrent callers wait for the
// in-flight call and receive its result. It runs fn without holding any hub lock.
func (h *Hub) publicRoadmapSingleflight(project string, fn func() (RetrievePublicRoadmapResult, error)) (RetrievePublicRoadmapResult, error) {
	h.publicRoadmapMu.Lock()
	if c, ok := h.publicRoadmapFlights[project]; ok {
		h.publicRoadmapMu.Unlock()
		<-c.done
		return c.res, c.err
	}
	if h.publicRoadmapFlights == nil {
		h.publicRoadmapFlights = map[string]*publicRoadmapFlight{}
	}
	c := &publicRoadmapFlight{done: make(chan struct{})}
	h.publicRoadmapFlights[project] = c
	h.publicRoadmapMu.Unlock()

	defer func() {
		h.publicRoadmapMu.Lock()
		delete(h.publicRoadmapFlights, project)
		h.publicRoadmapMu.Unlock()
		close(c.done)
	}()
	c.res, c.err = fn()
	return c.res, c.err
}

// RetrievePublicRoadmap fetches the project's public roadmap from its configured public source and
// records it as verified public content. It runs only when public_roadmap.enabled and
// public_roadmap.retrieve are both true; otherwise it returns ErrPublicRoadmapNotEnabled with no
// network call or disk write. Concurrent calls for one project coalesce into a single fetch.
func (h *Hub) RetrievePublicRoadmap(ctx context.Context, project string) (RetrievePublicRoadmapResult, error) {
	// Opt-in is checked before joining a flight, so a caller that arrives after retrieval was
	// disabled never receives a successful result from a leader that started earlier.
	if err := h.checkPublicRoadmapRetrieveEnabled(project); err != nil {
		return RetrievePublicRoadmapResult{Project: project}, err
	}
	// The shared flight must not die with the leader's context: one caller cancelling must not
	// fail the fetch for every coalesced follower, so the flight runs detached from cancellation.
	if ctx == nil {
		ctx = context.Background()
	}
	flightCtx := context.WithoutCancel(ctx)
	return h.publicRoadmapSingleflight(project, func() (RetrievePublicRoadmapResult, error) {
		return h.retrievePublicRoadmapOnce(flightCtx, project)
	})
}

// checkPublicRoadmapRetrieveEnabled returns ErrPublicRoadmapNotEnabled unless the project's
// sharing config enables public roadmap retrieval. It performs no network call and no write.
func (h *Hub) checkPublicRoadmapRetrieveEnabled(project string) error {
	if _, err := h.store.GetProject(project); err != nil {
		return err
	}
	sharing, err := h.ProjectSharing(project)
	if err != nil || !sharing.PublicRoadmapRetrieveEnabled() {
		return ErrPublicRoadmapNotEnabled
	}
	return nil
}

func (h *Hub) retrievePublicRoadmapOnce(ctx context.Context, project string) (RetrievePublicRoadmapResult, error) {
	out := RetrievePublicRoadmapResult{Project: project}
	proj, err := h.store.GetProject(project)
	if err != nil {
		return out, err
	}
	sharing, err := h.ProjectSharing(project)
	if err != nil || !sharing.PublicRoadmapRetrieveEnabled() {
		return out, ErrPublicRoadmapNotEnabled
	}
	tuple, reason := h.resolvePublicRoadmapTuple(sharing, proj, project)
	if reason != "" {
		return h.failPublicRetrieval(project, tuple, reason)
	}

	// The bindings behind If-None-Match are read together under h.roadmapMu, so a concurrent
	// revocation or push cannot land between the checks and the selection of the validator.
	h.roadmapMu.Lock()
	etag := h.publicRoadmapConditionalETag(project, tuple)
	revokedAtStart := h.publicRoadmapRevokedLocked(project)
	h.roadmapMu.Unlock()
	res, err := h.fetchPublicRoadmap(ctx, tuple, etag)
	if err != nil {
		return h.failPublicRetrieval(project, tuple, err.Error())
	}
	if res.NotModified {
		if etag == "" {
			return h.failPublicRetrieval(project, tuple, "public source returned HTTP 304 without If-None-Match")
		}
		return h.reconcileNotModified(ctx, project, tuple, revokedAtStart)
	}
	return h.applyPublicRoadmap(project, tuple, res, revokedAtStart)
}

// publicRoadmapRevokedLocked reports whether the stored verification is a failed (revoked) record.
// The caller holds h.roadmapMu.
func (h *Hub) publicRoadmapRevokedLocked(project string) bool {
	rec, err := h.store.LoadSourceVerification(project)
	return err == nil && rec != nil && rec.Status == model.VerificationFailed
}

// publicRoadmapStillAuthorizedLocked re-checks, under h.roadmapMu, that the project still opts in,
// its verification was not revoked, and its resolved source tuple has not drifted from the fetched one.
func (h *Hub) publicRoadmapStillAuthorizedLocked(project string, tuple publicRoadmapTuple, revokedAtStart bool) error {
	rec, recErr := h.store.LoadSourceVerification(project)
	if recErr != nil {
		return fmt.Errorf("public roadmap verification record is unreadable: %w", recErr)
	}
	// Only a revocation that landed during the flight blocks; restoring an already-revoked source is legitimate.
	if rec != nil && rec.Status == model.VerificationFailed && !revokedAtStart {
		return errors.New("public roadmap verification was revoked while retrieval was in flight")
	}
	proj, err := h.store.GetProject(project)
	if err != nil {
		return err
	}
	sharing, err := h.ProjectSharing(project)
	if err != nil || !sharing.PublicRoadmapRetrieveEnabled() {
		return ErrPublicRoadmapNotEnabled
	}
	cur, reason := h.resolvePublicRoadmapTuple(sharing, proj, project)
	if reason != "" || cur != tuple {
		return errors.New("public roadmap source changed while retrieval was in flight")
	}
	return nil
}

// resolvePublicRoadmapTuple resolves the source, path, and ref. A non-empty reason names an
// invalid source, a non-GitHub source, or an invalid path.
func (h *Hub) resolvePublicRoadmapTuple(sharing *model.SharingConfig, proj model.Project, project string) (publicRoadmapTuple, string) {
	source, sourceInvalid := sharing.EffectiveRoadmapSource(proj.Repo)
	roadmapPath, pathInvalid := sharing.EffectivePublicRoadmapPath(proj.Docs)
	tuple := publicRoadmapTuple{source: source, repo: model.NormalizeGitHubRepo(source), path: roadmapPath, ref: h.publicRoadmapRef(sharing, project)}
	switch {
	case sourceInvalid:
		return tuple, "roadmap source is invalid"
	case tuple.repo == "":
		return tuple, "roadmap source is not a public GitHub repository"
	case pathInvalid:
		return tuple, "public roadmap path is invalid"
	}
	return tuple, ""
}

// publicRoadmapConditionalETag returns the cached ETag only when every binding holds: the cache,
// the persisted verified record, the canonical snapshot, and the index all agree on the exact
// current content hash and the (source, path, ref) tuple. Otherwise it clears the cache and returns "".
func (h *Hub) publicRoadmapConditionalETag(project string, tuple publicRoadmapTuple) string {
	cache, ok := h.publicRoadmapCacheGet(project)
	if !ok || cache.etag == "" || cache.contentHash == "" ||
		cache.source != tuple.source || cache.path != tuple.path || cache.ref != tuple.ref {
		h.publicRoadmapCacheClear(project)
		return ""
	}
	rec, recErr := h.store.LoadSourceVerification(project)
	snap, snapErr := h.store.LoadRoadmapSnapshot(project)
	curHash, _, idxErr := h.index.GetSnapshotHash(project, "roadmap")
	if recErr == nil && rec != nil && rec.Status == model.VerificationVerified && rec.ContentHash != "" &&
		rec.SourceRepo == tuple.source && rec.SourcePath == tuple.path && rec.SourceRef == tuple.ref &&
		snapErr == nil && snap.PublicRetrieved && idxErr == nil && curHash != "" &&
		curHash == snap.ContentHash && curHash == rec.ContentHash && curHash == cache.contentHash {
		return cache.etag
	}
	h.publicRoadmapCacheClear(project)
	return ""
}

// fetchPublicRoadmap issues one GET for tuple, sending If-None-Match only when etag is non-empty.
// It must be called without h.roadmapMu held.
func (h *Hub) fetchPublicRoadmap(ctx context.Context, tuple publicRoadmapTuple, etag string) (PublicRoadmapFetchResult, error) {
	return h.publicRoadmapFetcherOrDefault().Fetch(ctx, PublicRoadmapFetchRequest{
		Repo: tuple.repo, Path: tuple.path, Ref: tuple.ref, ETag: etag,
	})
}

// fetchUnconditionalPublicRoadmap performs the single unconditional GET used by fallback branches.
// An unexpected 304 fails closed without another retry. It must be called without h.roadmapMu held.
func (h *Hub) fetchUnconditionalPublicRoadmap(ctx context.Context, project string, tuple publicRoadmapTuple, revokedAtStart bool) (RetrievePublicRoadmapResult, error) {
	res, err := h.fetchPublicRoadmap(ctx, tuple, "")
	if err != nil {
		return h.failPublicRetrieval(project, tuple, err.Error())
	}
	if res.NotModified {
		return h.failPublicRetrieval(project, tuple, "public source returned HTTP 304 without If-None-Match")
	}
	return h.applyPublicRoadmap(project, tuple, res, revokedAtStart)
}

// failPublicRetrieval clears the conditional cache and persists a failed verification record that
// leaves roadmap.json and materialized tickets untouched.
func (h *Hub) failPublicRetrieval(project string, tuple publicRoadmapTuple, reason string) (RetrievePublicRoadmapResult, error) {
	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()
	return h.failPublicRetrievalLocked(project, tuple, reason)
}

// failPublicRetrievalLocked is failPublicRetrieval for callers that already hold h.roadmapMu.
func (h *Hub) failPublicRetrievalLocked(project string, tuple publicRoadmapTuple, reason string) (RetrievePublicRoadmapResult, error) {
	h.publicRoadmapCacheClear(project)
	reason = sanitizePublicRoadmapReason(reason)
	out := RetrievePublicRoadmapResult{Project: project}
	rec := model.RoadmapVerificationRecord{
		Status:        model.VerificationFailed,
		VerifiedAt:    timePtr(time.Now().UTC().Truncate(time.Second)),
		Reason:        reason,
		SourceRepo:    tuple.source,
		SourcePath:    tuple.path,
		SourceRef:     tuple.ref,
		PublicManaged: true,
	}
	if err := h.store.SaveSourceVerification(project, rec); err != nil {
		return out, errors.Join(errors.New(reason), err)
	}
	out.Verification = rec
	return out, errors.New(reason)
}

func timePtr(t time.Time) *time.Time { return &t }

// maxPublicRoadmapReasonRunes bounds the verification reason persisted for a failed retrieval.
const maxPublicRoadmapReasonRunes = 200

// sanitizePublicRoadmapReason makes a failure reason safe to persist and return: control characters
// (including newlines) collapse to single spaces, the text is capped, and an empty reason gets a
// fixed fallback. The hub enforces this for every fetcher, not only the default HTTP fetcher.
func sanitizePublicRoadmapReason(reason string) string {
	clean := strings.Join(strings.FieldsFunc(reason, unicode.IsControl), " ")
	clean = strings.Join(strings.Fields(clean), " ")
	if clean == "" {
		return "public roadmap retrieval failed"
	}
	if runes := []rune(clean); len(runes) > maxPublicRoadmapReasonRunes {
		clean = string(runes[:maxPublicRoadmapReasonRunes])
	}
	return clean
}

// reconcileNotModified handles a 304 to a conditional GET. Under h.roadmapMu it re-checks every
// binding in order and either refreshes verified_at, preserves a revoked record, fails closed, or
// falls back to one unconditional GET against the current binding.
func (h *Hub) reconcileNotModified(ctx context.Context, project string, tuple publicRoadmapTuple, revokedAtStart bool) (RetrievePublicRoadmapResult, error) {
	h.roadmapMu.Lock()
	out, next, err := h.reconcileNotModifiedLocked(project, tuple)
	h.roadmapMu.Unlock()
	if next != nil {
		return h.fetchUnconditionalPublicRoadmap(ctx, project, *next, revokedAtStart)
	}
	return out, err
}

// reconcileNotModifiedLocked evaluates the seven 304 branches in order. A non-nil next asks the
// caller to fetch unconditionally against that tuple after releasing h.roadmapMu. The caller holds h.roadmapMu.
func (h *Hub) reconcileNotModifiedLocked(project string, tuple publicRoadmapTuple) (RetrievePublicRoadmapResult, *publicRoadmapTuple, error) {
	out := RetrievePublicRoadmapResult{Project: project}
	cache, cacheOK := h.publicRoadmapCacheGet(project)
	rec, recErr := h.store.LoadSourceVerification(project)
	sharing, sharingErr := h.ProjectSharing(project)
	proj, projErr := h.store.GetProject(project)
	snap, snapErr := h.store.LoadRoadmapSnapshot(project)
	curHash, _, idxErr := h.index.GetSnapshotHash(project, "roadmap")

	// 1. An unreadable verification record is never overwritten.
	if recErr != nil {
		h.publicRoadmapCacheClear(project)
		return out, nil, fmt.Errorf("public roadmap verification record is unreadable: %w", recErr)
	}
	// 2. A concurrent manual revocation wins: preserve the failed record unconditionally.
	if rec != nil && rec.Status == model.VerificationFailed {
		h.publicRoadmapCacheClear(project)
		out.Verification = *rec
		return out, nil, errors.New("public roadmap verification was revoked while retrieval was in flight")
	}
	// 3. Opt-out during the request withdraws retrieval without refreshing the record.
	if sharingErr != nil || !sharing.PublicRoadmapRetrieveEnabled() {
		h.publicRoadmapCacheClear(project)
		return out, nil, ErrPublicRoadmapNotEnabled
	}
	if projErr != nil {
		h.publicRoadmapCacheClear(project)
		return out, nil, projErr
	}
	// 4. A source or path that became invalid is a failure.
	curTuple, reason := h.resolvePublicRoadmapTuple(sharing, proj, project)
	if reason != "" {
		out2, err := h.failPublicRetrievalLocked(project, curTuple, reason)
		return out2, nil, err
	}
	// 5. A source, path, or ref edit during the request triggers one unconditional fetch.
	if curTuple != tuple {
		h.publicRoadmapCacheClear(project)
		return out, &curTuple, nil
	}
	// 6. Any other mismatch between snapshot, index, record, and cache triggers one unconditional fetch.
	if snapErr != nil || !snap.PublicRetrieved || idxErr != nil || curHash == "" ||
		snap.ContentHash != curHash || !cacheOK || cache.contentHash != curHash ||
		rec == nil || rec.Status != model.VerificationVerified ||
		rec.ContentHash != curHash || rec.SourceRepo != curTuple.source ||
		rec.SourcePath != curTuple.path || rec.SourceRef != curTuple.ref {
		h.publicRoadmapCacheClear(project)
		return out, &curTuple, nil
	}
	// 7. Everything matches: refresh verified_at only. No snapshot rewrite and no review cause.
	refreshed := *rec
	refreshed.VerifiedAt = timePtr(time.Now().UTC().Truncate(time.Second))
	if err := h.store.SaveSourceVerification(project, refreshed); err != nil {
		return out, nil, err
	}
	out.Verification = refreshed
	out.NoOp = true
	out.ContentHash = snap.ContentHash
	out.SyncedAt = snap.SyncedAt
	return out, nil, nil
}

// applyPublicRoadmap parses a 200 OK body and runs the shared sync with public provenance. The sync
// and the verification record are committed in one h.roadmapMu critical section, so a concurrent
// manual push or revocation cannot land between them. A sync failure persists a failed record
// rather than a verified one. It must be called without h.roadmapMu held.
func (h *Hub) applyPublicRoadmap(project string, tuple publicRoadmapTuple, res PublicRoadmapFetchResult, revokedAtStart bool) (RetrievePublicRoadmapResult, error) {
	entries, _ := model.ParseRoadmapMarkdown(string(res.Content), tuple.path)
	for i := range entries {
		entries[i].Visibility = model.VisibilityPublic
	}
	snap := model.RoadmapSnapshot{
		Entries:        entries,
		SourceRepo:     tuple.source,
		SourceRevision: res.Revision,
	}

	h.roadmapMu.Lock()
	defer h.roadmapMu.Unlock()
	// The same authorization the 304 path applies: a concurrent opt-out, manual revocation, or
	// source change during the fetch must not be overwritten by this verified snapshot.
	if err := h.publicRoadmapStillAuthorizedLocked(project, tuple, revokedAtStart); err != nil {
		h.publicRoadmapCacheClear(project)
		return RetrievePublicRoadmapResult{Project: project}, err
	}
	syncRes, syncErr := h.syncRoadmapLocked(project, snap, true)
	if syncErr != nil {
		reason := "roadmap snapshot could not be stored"
		if errors.Is(syncErr, store.ErrSnapshotTooLarge) {
			reason = "roadmap snapshot exceeds size limit"
		}
		return h.failPublicRetrievalLocked(project, tuple, reason)
	}

	rec := model.RoadmapVerificationRecord{
		Status:         model.VerificationVerified,
		VerifiedAt:     timePtr(time.Now().UTC().Truncate(time.Second)),
		ContentHash:    syncRes.ContentHash,
		SourceRepo:     tuple.source,
		SourcePath:     tuple.path,
		SourceRef:      tuple.ref,
		SourceRevision: res.Revision,
		SourceURL:      res.SourceURL,
		PublicManaged:  true,
	}
	out := RetrievePublicRoadmapResult{Project: project, ContentHash: syncRes.ContentHash, NoOp: syncRes.NoOp, SyncedAt: syncRes.SyncedAt}
	if err := h.store.SaveSourceVerification(project, rec); err != nil {
		h.publicRoadmapCacheClear(project)
		return out, err
	}
	h.publicRoadmapCacheSet(project, publicRoadmapCacheEntry{
		source: tuple.source, path: tuple.path, ref: tuple.ref,
		etag: res.ETag, revision: res.Revision, sourceURL: res.SourceURL, contentHash: syncRes.ContentHash,
	})
	out.Verification = rec
	return out, nil
}
