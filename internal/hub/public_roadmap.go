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
