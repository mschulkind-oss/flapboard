// Package cli implements the flapboard command-line interface.
// Architecture and invariants: docs/reference/happy-path-onboarding-and-goldfish/README.md
// Architecture and invariants: docs/reference/sidings-upstream-github-feedback/README.md
package cli

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/demo"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/server"
	"github.com/mschulkind-oss/flapboard/internal/store"
	githubsync "github.com/mschulkind-oss/flapboard/internal/sync/github"
	"github.com/mschulkind-oss/flapboard/internal/web"
)

// Version is injected at build time via -ldflags.
var Version = "dev"

type stringSlice []string

func (s *stringSlice) String() string { return strings.Join(*s, ",") }
func (s *stringSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// Run dispatches a CLI invocation and returns the process exit code.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	// Accept --caller-project <slug> (or --caller-project=<slug>) before the subcommand so any
	// host CLI call can override default_project / FLAPBOARD_CALLER_PROJECT for kind: proxy tokens.
	if cp, trimmed, ok, flagErr := extractLeadingCallerProjectFlag(args); flagErr != nil {
		_, _ = fmt.Fprintf(stderr, "error: %v\n", flagErr)
		return 2
	} else if ok {
		prev, hadPrev := os.LookupEnv("FLAPBOARD_CALLER_PROJECT")
		_ = os.Setenv("FLAPBOARD_CALLER_PROJECT", cp)
		defer func() {
			if hadPrev {
				_ = os.Setenv("FLAPBOARD_CALLER_PROJECT", prev)
			} else {
				_ = os.Unsetenv("FLAPBOARD_CALLER_PROJECT")
			}
		}()
		args = trimmed
		if len(args) == 0 {
			printUsage(stderr)
			return 2
		}
	}
	cmd := args[0]
	rest := args[1:]

	var err error
	switch cmd {
	case "init":
		err = cmdInit(rest, stdout, stderr)
	case "serve":
		err = cmdServe(rest, stdout, stderr)
	case "reindex":
		err = cmdReindex(rest, stdout, stderr)
	case "doctor":
		err = cmdDoctor(rest, stdout, stderr)
	case "github":
		err = cmdGithub(rest, stdout, stderr)
	case "auth":
		err = cmdAuth(rest, stdout, stderr)
	case "paths":
		err = cmdPaths(rest, stdout, stderr)
	case "seed-demo":
		err = cmdSeedDemo(rest, stdout, stderr)
	case "adopt":
		err = cmdAdopt(rest, stdout, stderr)
	case "projects":
		err = cmdProjects(rest, stdout, stderr)
	case "file":
		err = cmdFile(rest, stdin, stdout, stderr)
	case "feedback":
		err = cmdFeedback(rest, stdin, stdout, stderr)
	case "survey":
		err = cmdSurvey(rest, stdin, stdout, stderr)
	case "comment":
		err = cmdComment(rest, stdin, stdout, stderr)
	case "show":
		err = cmdShow(rest, stdout, stderr)
	case "pr":
		err = cmdPR(rest, stdout, stderr)
	case "list":
		err = cmdList(rest, stdout, stderr)
	case "search":
		err = cmdSearch(rest, stdout, stderr)
	case "update":
		err = cmdUpdate(rest, stdin, stdout, stderr)
	case "move":
		err = cmdMove(rest, stdout, stderr)
	case "merge":
		err = cmdMerge(rest, stdout, stderr)
	case "attention":
		err = cmdAttention(rest, stdout, stderr)
	case "ack":
		err = cmdAck(rest, stdout, stderr)
	case "defer":
		err = cmdDefer(rest, stdout, stderr)
	case "unwatch", "mute":
		err = cmdUnwatch(rest, stdout, stderr)
	case "watch":
		err = cmdWatch(rest, stdout, stderr)
	case "branch-event":
		err = cmdBranchEvent(rest, stdout, stderr)
	case "release-event":
		err = cmdReleaseEvent(rest, stdout, stderr)
	case "graph":
		err = cmdGraph(rest, stdout, stderr)
	case "subscribe":
		err = cmdSubscribe(rest, false, stdout, stderr)
	case "unsubscribe":
		err = cmdSubscribe(rest, true, stdout, stderr)
	case "policy":
		err = cmdPolicy(rest, stdout, stderr)
	case "trust":
		err = cmdTrust(rest, stdout, stderr)
	case "version", "--version", "-v":
		_, _ = fmt.Fprintf(stdout, "flapboard %s\n", Version)
		return 0
	case "docs":
		err = cmdDocs(rest, stdout, stderr)
	case "roadmap":
		err = cmdRoadmap(rest, stdout, stderr)
	case "charter":
		err = cmdCharter(rest, stdout, stderr)
	case "roadmap-version":
		err = cmdRoadmapVersion(rest, stdout, stderr)
	case "__schema":
		err = cmdSchema(rest, stdout, stderr)
	case "help", "--help", "-h":
		printUsage(stdout)
		return 0
	case "project":
		_, _ = fmt.Fprintf(stderr, "unknown command %q — did you mean \"flapboard projects\"?\n\n", cmd)
		printUsage(stderr)
		return 2
	case "inbox":
		_, _ = fmt.Fprint(stderr, "unknown command \"inbox\" — use:\n"+
			"  flapboard attention --for <slug>   check pending unanswered attention for your project(s)\n"+
			"  flapboard list --project inbox     list tickets in the untargeted inbox holding queue\n")
		return 2
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n", cmd)
		printUsage(stderr)
		return 2
	}

	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(stderr, "error: %v\n", err)
		for i, step := range nextSteps(err, args[0]) {
			prefix := "  or: "
			if i == 0 {
				prefix = "next: "
			}
			_, _ = fmt.Fprintf(stderr, "%s%s\n", prefix, step)
		}
		return 1
	}
	return 0
}

// nextSteps returns concrete, context-aware next commands (or owner handoffs)
// for a CLI failure. The first entry is printed as "next:", the rest as "or:".
// Output goes to stderr only, so stdout stays machine-clean.
func nextSteps(err error, cmd string) []string {
	if err == nil {
		return nil
	}
	msg := err.Error()
	var steps []string
	var hs *httpStatusError
	var urlErr *url.Error

	switch {
	case projectMissingRE.MatchString(msg):
		slug := ""
		for _, g := range projectMissingRE.FindStringSubmatch(msg)[1:] {
			if g != "" {
				slug = g
				break
			}
		}
		steps = []string{
			fmt.Sprintf("flapboard adopt %s  (register the project, then retry)", slug),
			fmt.Sprintf("flapboard file --siding %s --title \"...\"  (file into a siding for an unadopted project)", slug),
			fmt.Sprintf("flapboard projects --query %s  (search for a similar project slug)", slug),
		}
	case errors.As(err, &hs):
		if hs.hint != "" {
			steps = append(steps, hs.hint)
		}
		switch hs.statusCode {
		case http.StatusUnauthorized:
			if os.Getenv("FLAPBOARD_AUTH") == "proxy" {
				steps = append(steps, "FLAPBOARD_AUTH=proxy is set: the trusted proxy must send X-Actor; check it with: flapboard doctor --client")
			} else {
				if hs.tokenPath != "" {
					steps = append(steps, fmt.Sprintf("the hub rejected the token in %s: replace that file with a valid token, or remove it so another token source is used", hs.tokenPath))
				}
				steps = append(steps, "check your token with: flapboard doctor --client (set FLAPBOARD_TOKEN_FILE to a valid token)")
				steps = append(steps, "owner handoff: ask the hub owner (host admin) to issue or rotate your token")
			}
		case http.StatusForbidden:
			if hs.code == "project_out_of_scope" {
				steps = append(steps, "owner handoff: your token is not bound to this project; ask the hub owner to add it to your token's scope, or set FLAPBOARD_CALLER_PROJECT to a project your token is bound to")
			} else if hs.code == "read_only" {
				steps = append(steps, "owner handoff: the hub runs in read-only mode; ask the host admin to restart it without --read-only")
			} else {
				steps = append(steps, "owner handoff: this action is not allowed for your token; ask the host admin to grant access, then check with: flapboard doctor --client")
			}
		}
	case errors.As(err, &urlErr):
		steps = []string{
			"flapboard doctor --client  (check the hub URL in FLAPBOARD_URL / --url and reachability)",
			"flapboard serve  (if you are the host, start the hub first)",
		}
	case strings.Contains(msg, "flag provided but not defined") || strings.Contains(msg, "invalid value") || strings.Contains(msg, "flag needs an argument"):
		steps = []string{fmt.Sprintf("flapboard %s --help  (see the valid flags)", cmd)}
	}
	return steps
}

// projectMissingRE matches every spelling of a missing/unadopted project:
// the CLI's own "not found", the store's "project not adopted: <slug>", and the
// hub's "project \"<slug>\" is not adopted" / "target project ... is not adopted".
var projectMissingRE = regexp.MustCompile(`project "([^"]+)" not found|project "([^"]+)" is not adopted|project not adopted: "([^"]+)"`)

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `flapboard — local-first cross-agent ticketing & feedback hub

Usage: flapboard <command> [flags]

Host / admin commands:
  init       Initialize config, private Markdown store, and bearer token
  serve      Run the HTTP/SSE API server and embedded read-only Web UI
  reindex    Rebuild SQLite + FTS5 index from canonical Markdown files
  doctor     Verify config, store, token permissions, and SQLite/FTS5 health (or hub reachability with --client)
  github     Check GitHub upstream readiness or enable opt-in ('github status|enable')
  auth       Mint a single-use human browser login URL ('auth browser')
  paths      Print resolved config, canonical store, and ephemeral index/WAL paths
  seed-demo  Populate a store with a fictional demo dataset for local dev

Client commands (use FLAPBOARD_URL, FLAPBOARD_TOKEN, FLAPBOARD_ACTOR):
  adopt      Register a new project with searchable metadata (optionally pulling from inbox)
  projects   List/search projects ('projects show <slug>', 'projects update <slug>')
  file       Create a new ticket
  feedback   File feedback for Flapboard into flapboard-feedback siding
  survey     Create or manage a targeted feedback survey (--to, --to-topic, --to-all, 'pause|resume|publish|skip')
  comment    Add a comment/reply (--reply-to, --to, or inline @project), or 'comment resolve|reopen'
  show       Display one or more tickets and their branching comment threads (--thread <cid>)
  pr         Track a GitHub PR by URL ('pr track <url>') or propose a SHA-pinned PR action ('pr review|merge|close|approve-ci|create')
  list       List tickets matching filters
  search     Full-text search across tickets and comments (FTS5)
  update     Update ticket status, priority, severity, labels, or title
  move       Move a ticket to another adopted project
  merge      Merge duplicate ticket(s) into a canonical target ticket
  attention  Show persistent unanswered tickets & replies waiting on your project(s) (--for), or the Needs You queue (--human)
  ack        Acknowledge one or more tickets' latest activity without posting a comment (--as)
  defer      Defer one ticket revision's attention wake for a bounded TTL (--revision, --ttl, --cancel)
  unwatch    Remove your project from a ticket's watchers and ack (alias: mute)
  watch      Catch up on pending attention (--for) and stream live SSE events
  graph      Show a ticket's policy-filtered dependency graph (--direction, --limit, --cursor, --json)
  subscribe  Subscribe your project to a ticket's lifecycle transitions (--on, --list, --remove)
  unsubscribe Remove your project's lifecycle subscription to a ticket
  policy     Explain effective policy decisions and visible rules ('policy explain|rules')
  trust      Set or review ticket/comment trust with canonical history ('trust set|history')
  version    Print version
  docs       List every command grouped by task (--output json for agents; 'docs sync' pushes checkout docs)
  roadmap    Sync a checkout roadmap ('roadmap sync') or show a project's roadmap ('roadmap <project>')
  charter    Show a project's published charter ('charter show') or publish one ('charter publish')
  roadmap-version  Owner audience roadmap versions ('roadmap-version list|publish|request-refresh|verify')
  __schema   Emit the machine-readable command schema as JSON

Examples:
  flapboard init
  flapboard doctor
  flapboard docs --output json

Run 'flapboard docs' for the full command index.
`)
}

func cmdInit(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	storeDir := fs.String("store", "", "path to canonical Markdown store directory")
	dbPath := fs.String("db", "", "path to ephemeral SQLite database")
	bindAddr := fs.String("bind", config.DefaultBindAddr, "default bind address")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, tok, tokPath, err := config.Init(*cfgPath, *storeDir, *dbPath, *bindAddr)
	if err != nil {
		return err
	}
	resolvedCfg := *cfgPath
	if resolvedCfg == "" {
		resolvedCfg, _ = config.DefaultConfigPath()
	}

	_, _ = fmt.Fprintf(stdout, "Initialized flapboard:\n")
	_, _ = fmt.Fprintf(stdout, "  config: %s\n", resolvedCfg)
	_, _ = fmt.Fprintf(stdout, "  store:  %s\n", cfg.StoreDir)
	_, _ = fmt.Fprintf(stdout, "  db:     %s\n", cfg.DBPath)
	_, _ = fmt.Fprintf(stdout, "  token:  %s (0600)\n", tokPath)
	_, _ = fmt.Fprintf(stdout, "\nExport for clients:\n")
	_, _ = fmt.Fprintf(stdout, "  export FLAPBOARD_URL=http://%s\n", cfg.BindAddr)
	_, _ = fmt.Fprintf(stdout, "  export FLAPBOARD_TOKEN=%s\n", tok)
	writeForwardPointers(stderr,
		"flapboard serve   (Web UI at http://"+cfg.BindAddr+")",
		"flapboard doctor",
		"flapboard adopt <slug>")
	return nil
}

type resolvedPaths struct {
	ConfigPath string `json:"config_path"`
	StoreDir   string `json:"store_dir"`
	DBPath     string `json:"db_path"`
	WALPath    string `json:"wal_path"`
}

func cmdPaths(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("paths", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("paths accepts no positional arguments (got %d)", fs.NArg())
	}

	resolvedCfg := strings.TrimSpace(*cfgPath)
	if resolvedCfg == "" {
		var err error
		resolvedCfg, err = config.DefaultConfigPath()
		if err != nil {
			return err
		}
	}

	var storeDir, dbPath string
	cfg, err := config.Load(resolvedCfg)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		storeDir, err = config.DefaultStoreDir()
		if err != nil {
			return err
		}
		dbPath, err = config.DefaultDBPath()
		if err != nil {
			return err
		}
	} else {
		storeDir = cfg.StoreDir
		if storeDir == "" {
			storeDir, err = config.DefaultStoreDir()
			if err != nil {
				return err
			}
		}
		dbPath = cfg.DBPath
		if dbPath == "" {
			dbPath, err = config.DefaultDBPath()
			if err != nil {
				return err
			}
		}
	}

	out := resolvedPaths{
		ConfigPath: resolvedCfg,
		StoreDir:   storeDir,
		DBPath:     dbPath,
		WALPath:    dbPath + "-wal",
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	_, _ = fmt.Fprintf(stdout, "config: %s\n", out.ConfigPath)
	_, _ = fmt.Fprintf(stdout, "store:  %s\n", out.StoreDir)
	_, _ = fmt.Fprintf(stdout, "db:     %s\n", out.DBPath)
	_, _ = fmt.Fprintf(stdout, "wal:    %s\n", out.WALPath)
	return nil
}

func cmdServe(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	bindOverride := fs.String("bind", "", "override bind address (e.g. 127.0.0.1:8311)")
	storeDirOverride := fs.String("store-dir", "", "override canonical store directory")
	dbPathOverride := fs.String("db-path", "", "override ephemeral SQLite DB path")
	trustActor := fs.Bool("trust-actor-header", false, "trust X-Actor and enforce X-Scope-Project from loopback reverse proxy")
	devMode := fs.Bool("dev", false, "reload Web UI templates and CSS from disk on every request")
	devWebDir := fs.String("dev-web-dir", "", "path to the web package directory (locates static/favicon.svg) in --dev mode")
	disableWebUI := fs.Bool("disable-web-ui", false, "disable the embedded read-only Web UI")
	readOnly := fs.Bool("read-only", false, "refuse all write HTTP methods (safe for read-only store previews)")
	vantageURL := fs.String("vantage-url", "", "base URL of a running Vantage instance for doc links (also FLAPBOARD_VANTAGE_URL)")
	initIfMissing := fs.Bool("init-if-missing", false, "initialize config and dev store if config file does not exist")
	verbose := fs.Bool("verbose", false, "enable verbose HTTP request logging (also FLAPBOARD_VERBOSE=1)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolvedCfg := *cfgPath
	if resolvedCfg == "" {
		var err error
		resolvedCfg, err = config.DefaultConfigPath()
		if err != nil {
			return err
		}
	}

	if *initIfMissing {
		if _, err := os.Stat(resolvedCfg); os.IsNotExist(err) {
			base := filepath.Dir(resolvedCfg)
			if _, _, _, err := config.Init(resolvedCfg, filepath.Join(base, "store"), filepath.Join(base, "flapboard.db"), config.DefaultBindAddr); err != nil {
				return err
			}
		}
	}

	cfg, err := config.Load(resolvedCfg)
	if err != nil {
		return err
	}
	var bindAddrs []string
	if *bindOverride != "" {
		cfg.BindAddr = *bindOverride
		bindAddrs = []string{*bindOverride}
	} else {
		bindAddrs = cfg.EffectiveBindAddrs()
	}
	if *storeDirOverride != "" {
		cfg.StoreDir = *storeDirOverride
	}
	if *dbPathOverride != "" {
		cfg.DBPath = *dbPathOverride
	}

	if err := validateTrustActorBindAddrs(*trustActor, bindAddrs); err != nil {
		return err
	}

	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		return err
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		_ = idx.Close()
		return err
	}
	defer func() { _ = h.Close() }()

	// Disable unauthenticated read-only Web UI when binding beyond loopback/Tailscale CGNAT unless --dev or --read-only is set.
	webDisabled := shouldDisableWebUI(bindAddrs, *disableWebUI, *devMode, *readOnly)
	isVerbose := *verbose || os.Getenv("FLAPBOARD_VERBOSE") == "1" || strings.EqualFold(os.Getenv("FLAPBOARD_VERBOSE"), "true")

	vURL := strings.TrimSpace(*vantageURL)
	if vURL == "" {
		vURL = strings.TrimSpace(os.Getenv("FLAPBOARD_VANTAGE_URL"))
	}
	if vURL == "" {
		vURL = strings.TrimSpace(cfg.VantageURL)
	}
	linkCfg := web.LinkConfig{
		VantageURL:        vURL,
		VantageDocPattern: cfg.VantageDocPattern,
		Projects:          make(map[string]web.ProjectLinkConfig, len(cfg.Projects)),
	}
	for slug, pc := range cfg.Projects {
		if pc.VantageURL != "" || pc.DefaultBranch != "" {
			linkCfg.Projects[slug] = web.ProjectLinkConfig{
				VantageURL:    pc.VantageURL,
				DefaultBranch: pc.DefaultBranch,
			}
		}
	}

	logger := slog.New(slog.NewTextHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	srv, err := server.New(h, server.Options{
		TrustActorHeader:   *trustActor,
		DevMode:            *devMode,
		DevWebDir:          *devWebDir,
		DisableWebUI:       webDisabled,
		ReadOnly:           *readOnly,
		ConfigPath:         resolvedCfg,
		LinkConfig:         linkCfg,
		Logger:             logger,
		Verbose:            isVerbose,
		CanonicalLocalhost: anyLoopbackBind(bindAddrs),
	})
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()

	listeners := make([]net.Listener, 0, len(bindAddrs))
	for _, addr := range bindAddrs {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			for _, prev := range listeners {
				_ = prev.Close()
			}
			return fmt.Errorf("listen %s: %w", addr, err)
		}
		listeners = append(listeners, ln)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if *readOnly {
		go watchStoreReadOnly(ctx, cfg.StoreDir, h, logger)
	}
	startGitHubSyncFor(ctx, srv, h, *readOnly, githubsync.ExecRunner{}, stderr)
	startBridgeSync(ctx, h, *readOnly, stderr)

	for _, ln := range listeners {
		_, _ = fmt.Fprintf(stdout, "flapboard listening on http://%s (store=%s, web_ui=%v, dev=%v)\n",
			ln.Addr().String(), cfg.StoreDir, !webDisabled, *devMode)
	}

	return serveListeners(ctx, listeners, srv.Handler())
}

func cmdAuth(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stdout, "usage: flapboard auth browser [flags]")
		return nil
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "browser":
		return cmdAuthBrowser(rest, stdout, stderr)
	case "help", "-h", "--help":
		_, _ = fmt.Fprintln(stdout, "usage: flapboard auth browser [flags]")
		return nil
	default:
		return fmt.Errorf("unknown auth subcommand %q (expected browser)", sub)
	}
}

func cmdAuthBrowser(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("auth browser", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	baseURL := fs.String("url", "", "hub base URL (defaults to FLAPBOARD_URL, client_url, or http://<bind_addr>)")
	noOpen := fs.Bool("no-open", false, "print the login URL without launching a browser")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolvedCfg := strings.TrimSpace(*cfgPath)
	if resolvedCfg == "" {
		var err error
		resolvedCfg, err = config.DefaultConfigPath()
		if err != nil {
			return err
		}
	}
	humanTok, err := config.LoadHumanToken(config.HumanTokenPath(resolvedCfg))
	if err != nil {
		return err
	}

	hubURL := strings.TrimSpace(*baseURL)
	if hubURL == "" {
		hubURL = strings.TrimSpace(os.Getenv("FLAPBOARD_URL"))
	}
	if hubURL == "" {
		if cfg, err := config.Load(resolvedCfg); err == nil {
			if cfg.ClientURL != "" {
				hubURL = cfg.ClientURL
			} else if cfg.BindAddr != "" {
				hubURL = "http://" + strings.Replace(cfg.BindAddr, "127.0.0.1", "localhost", 1)
			}
		}
	}
	if hubURL == "" {
		hubURL = "http://" + strings.Replace(config.DefaultBindAddr, "127.0.0.1", "localhost", 1)
	}
	hubURL = strings.TrimRight(hubURL, "/")

	req, err := http.NewRequest(http.MethodPost, hubURL+"/v1/auth/human-code", nil)
	if err != nil {
		return fmt.Errorf("build human-code request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+humanTok)

	httpClient := &http.Client{Timeout: 10 * time.Second}
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request human auth code from %s: %w", hubURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return fmt.Errorf("read human-code response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("human-code request failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var out struct {
		Code      string `json:"code"`
		URL       string `json:"url"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.Unmarshal(bodyBytes, &out); err != nil {
		return fmt.Errorf("decode human-code response: %w", err)
	}
	fullURL := hubURL + out.URL

	if !*noOpen {
		openBrowserBestEffort(fullURL)
	}

	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"url":        fullURL,
			"expires_at": out.ExpiresAt,
		})
	}
	_, _ = fmt.Fprintf(stdout, "Open in browser (single-use, expires %s):\n%s\n", out.ExpiresAt, fullURL)
	return nil
}

func openBrowserBestEffort(targetURL string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", targetURL)
	case "linux":
		cmd = exec.Command("xdg-open", targetURL)
	default:
		return
	}
	_ = cmd.Start()
}

// githubProbeRunner is used by `flapboard github status` and overridden in tests.
var githubProbeRunner githubsync.Runner = githubsync.ExecRunner{}

func cmdGithub(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stdout, "usage: flapboard github <status|enable|disable> [flags]")
		return nil
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "status":
		return cmdGithubStatus(rest, stdout, stderr)
	case "enable":
		return cmdGithubEnable(rest, stdout, stderr)
	case "disable":
		return cmdGithubSet(false, rest, stdout, stderr)
	case "help", "-h", "--help":
		_, _ = fmt.Fprintln(stdout, "usage: flapboard github <status|enable|disable> [flags]")
		return nil
	default:
		return fmt.Errorf("unknown github subcommand %q (expected status, enable, or disable)", sub)
	}
}

func cmdGithubStatus(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("github status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	baseURL := fs.String("url", "", "query a running flapboard hub instead of probing locally")
	token := fs.String("token", "", "bearer token for --url")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var st githubsync.GitHubStatus
	useRemote := strings.TrimSpace(*baseURL) != "" || (strings.TrimSpace(*cfgPath) == "" && strings.TrimSpace(os.Getenv("FLAPBOARD_URL")) != "")
	if useRemote {
		c, err := newClientWithStderr(*baseURL, *token, "", stderr)
		if err != nil {
			return err
		}
		if err := c.doJSON(http.MethodGet, "/v1/github/status", nil, "", &st); err != nil {
			return err
		}
	} else {
		resolvedCfg := strings.TrimSpace(*cfgPath)
		if resolvedCfg == "" {
			var err error
			resolvedCfg, err = config.DefaultConfigPath()
			if err != nil {
				return err
			}
		}
		upstreamEnabled := false
		if cfg, err := config.Load(resolvedCfg); err == nil {
			upstreamEnabled = cfg.GitHubUpstream.Enabled
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		st = githubsync.ProbeStatus(context.Background(), githubProbeRunner, upstreamEnabled, false)
	}

	if *jsonOut {
		return writeIndentedJSON(stdout, st)
	}
	_, _ = fmt.Fprintf(stdout, "gh_installed: %v", st.GHInstalled)
	if st.GHVersion != "" {
		_, _ = fmt.Fprintf(stdout, " (%s)", st.GHVersion)
	} else if st.InstallHint != "" {
		_, _ = fmt.Fprintf(stdout, " (install: %s)", st.InstallHint)
	}
	_, _ = fmt.Fprintln(stdout)
	_, _ = fmt.Fprintf(stdout, "gh_authenticated: %v", st.GHAuthenticated)
	if st.GHUser != "" {
		_, _ = fmt.Fprintf(stdout, " (user: %s)", st.GHUser)
	} else if st.AuthHint != "" {
		_, _ = fmt.Fprintf(stdout, " (run: %s)", st.AuthHint)
	}
	_, _ = fmt.Fprintln(stdout)
	_, _ = fmt.Fprintf(stdout, "upstream_enabled: %v\n", st.UpstreamEnabled)
	_, _ = fmt.Fprintf(stdout, "ready: %v\n", st.Ready)
	if st.ReadOnly {
		_, _ = fmt.Fprintln(stdout, "read_only: true")
	}
	if rl := st.RateLimit; rl != nil {
		po := rl.Poller
		if !po.Running {
			_, _ = fmt.Fprintln(stdout, "poller: not running in this process (or sync is off)")
		} else {
			_, _ = fmt.Fprintf(stdout, "poller: running since %s, %d cycles, last at %s, %d repos (%d idle)\n", po.StartedAt, po.Cycles, po.LastCycleAt, po.Repos, po.Idle)
		}
		if rl.QuotaKnown {
			line := fmt.Sprintf("rate_limit: %d of %d %s requests left", rl.Remaining, rl.Limit, rl.Resource)
			if rl.ResetAt != "" {
				line += ", resets " + rl.ResetAt
			}
			_, _ = fmt.Fprintln(stdout, line)
		} else {
			_, _ = fmt.Fprintln(stdout, "rate_limit: unknown (no rate-limit headers seen yet)")
		}
		_, _ = fmt.Fprintf(stdout, "sync_last_hour: %d paid, %d free (304) requests; %d since start\n", rl.PaidLastHour, rl.FreeLastHour, rl.RequestsTotal)
		if rl.LastRequestAt != "" {
			_, _ = fmt.Fprintf(stdout, "last_request: %s\n", rl.LastRequestAt)
		}
		if rl.LastError != "" {
			_, _ = fmt.Fprintf(stdout, "last_error: %s (at %s)\n", rl.LastError, rl.LastErrorAt)
		}
		if rl.Limited() {
			_, _ = fmt.Fprintf(stdout, "sync_paused_until: %s (%s)\n", rl.PausedUntil, rl.PauseReason)
		}
	}
	return nil
}

func cmdGithubEnable(args []string, stdout, stderr io.Writer) error {
	return cmdGithubSet(true, args, stdout, stderr)
}

// cmdGithubSet enables or disables GitHub upstream filing. Without --siding it toggles the
// legacy global github_upstream.enabled; with --siding <slug> it adds or removes that siding
// in github_upstream.sidings and leaves the global flag untouched.
func cmdGithubSet(enable bool, args []string, stdout, stderr io.Writer) error {
	name := "github disable"
	if enable {
		name = "github enable"
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	siding := fs.String("siding", "", "limit the change to one siding slug (github_upstream.sidings)")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	resolvedCfg := strings.TrimSpace(*cfgPath)
	if resolvedCfg == "" {
		var err error
		resolvedCfg, err = config.DefaultConfigPath()
		if err != nil {
			return err
		}
	}
	slug := strings.TrimSpace(*siding)
	var cfg *config.Config
	var err error
	switch {
	case slug != "" && enable:
		cfg, err = config.EnableGitHubUpstreamSiding(resolvedCfg, slug)
	case slug != "":
		cfg, err = config.DisableGitHubUpstreamSiding(resolvedCfg, slug)
	case enable:
		cfg, err = config.EnableGitHubUpstream(resolvedCfg)
	default:
		cfg, err = config.DisableGitHubUpstream(resolvedCfg)
	}
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(stdout, cfg.GitHubUpstream)
	}
	if slug != "" {
		_, _ = fmt.Fprintf(stdout, "github_upstream.sidings: %v (siding %s enabled: %v, updated %s)\n", cfg.GitHubUpstream.Sidings, slug, cfg.GitHubUpstream.IsSidingEnabled(slug), resolvedCfg)
		return nil
	}
	_, _ = fmt.Fprintf(stdout, "github_upstream.enabled: %v (updated %s)\n", cfg.GitHubUpstream.Enabled, resolvedCfg)
	return nil
}

// startGitHubSync wires the outbound GitHub comment publisher and launches the
// inbound GitHub poller. The host daemon is the only sync writer, so neither is
// enabled under --read-only. It reports whether sync was started.
func startGitHubSync(ctx context.Context, h *hub.Hub, readOnly bool, runner githubsync.Runner, stderr io.Writer) bool {
	return startGitHubSyncFor(ctx, nil, h, readOnly, runner, stderr)
}

// startBridgeSync runs the daemon's bridge auto-sync loop in the background. It
// is skipped under --read-only, matching the GitHub sync gate.
func startBridgeSync(ctx context.Context, h *hub.Hub, readOnly bool, stderr io.Writer) bool {
	if readOnly {
		return false
	}
	cfg := h.Config()
	if cfg == nil || len(cfg.Bridges) == 0 {
		return false
	}
	logger := log.New(stderr, "bridge-sync: ", log.LstdFlags)
	go h.NewBridgeSyncer(logger).Run(ctx)
	return true
}

// startGitHubSyncFor is startGitHubSync plus, when srv is non-nil, wiring of the
// server's PR tracking fetcher (POST /v1/prs/track).
func startGitHubSyncFor(ctx context.Context, srv *server.Server, h *hub.Hub, readOnly bool, runner githubsync.Runner, stderr io.Writer) bool {
	if readOnly {
		return false
	}
	pub := &githubsync.Publisher{Runner: runner}
	h.SetPRMutator(pub)
	h.SetCommentPublisher(hub.PublishCommentFunc(func(ctx context.Context, ref model.ExternalRef, body string) (hub.ExternalPublishResult, error) {
		res, err := pub.PublishComment(ctx, ref, body)
		if err != nil {
			return hub.ExternalPublishResult{}, err
		}
		return hub.ExternalPublishResult{
			ExternalID:  res.ExternalID,
			ExternalURL: res.ExternalURL,
		}, nil
	}))
	h.SetIssueCreator(hub.CreateIssueFunc(func(ctx context.Context, repo, title, body string) (hub.IssueResult, error) {
		res, err := pub.CreateIssue(ctx, repo, title, body)
		if err != nil {
			return hub.IssueResult{}, err
		}
		return hub.IssueResult{
			Number: res.Number,
			URL:    res.URL,
			Key:    res.Key,
		}, nil
	}))
	h.SetIssueCloser(hub.CloseIssueFunc(pub.CloseIssue))
	syncer := githubsync.New(h, log.New(stderr, "", log.LstdFlags))
	syncer.Runner = runner
	if srv != nil {
		srv.SetPRFetcher(syncer)
	}
	go syncer.Run(ctx)
	return true
}

func validateTrustActorBindAddrs(trustActor bool, bindAddrs []string) error {
	if !trustActor {
		return nil
	}
	for _, addr := range bindAddrs {
		if !server.IsLoopbackAddr(addr) {
			return fmt.Errorf("--trust-actor-header requires a loopback bind address (got %q)", addr)
		}
	}
	return nil
}

func shouldDisableWebUI(bindAddrs []string, disableFlag, devMode, readOnly bool) bool {
	if disableFlag {
		return true
	}
	if devMode || readOnly {
		return false
	}
	for _, addr := range bindAddrs {
		if !server.IsTrustedLocalAddr(addr) {
			return true
		}
	}
	return false
}

func serveListeners(ctx context.Context, listeners []net.Listener, handler http.Handler) error {
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	servers := make([]*http.Server, len(listeners))
	for i, ln := range listeners {
		servers[i] = &http.Server{
			Addr:              ln.Addr().String(),
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
			BaseContext:       func(net.Listener) context.Context { return runCtx },
		}
	}

	go func() {
		<-runCtx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var shutWG sync.WaitGroup
		for _, s := range servers {
			shutWG.Add(1)
			go func(srv *http.Server) {
				defer shutWG.Done()
				if err := srv.Shutdown(shutCtx); err != nil {
					_ = srv.Close()
				}
			}(s)
		}
		shutWG.Wait()
	}()

	errCh := make(chan error, len(servers))
	var wg sync.WaitGroup
	for i, ln := range listeners {
		wg.Add(1)
		go func(srv *http.Server, l net.Listener) {
			defer wg.Done()
			if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
				select {
				case errCh <- err:
				default:
				}
				runCancel()
			}
		}(servers[i], ln)
	}
	wg.Wait()
	close(errCh)
	if err, ok := <-errCh; ok {
		return err
	}
	return nil
}

func cmdReindex(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("reindex", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml (for local reindex)")
	baseURL := fs.String("url", "", "hub URL (triggers POST /v1/admin/reindex)")
	token := fs.String("token", "", "bearer token")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *baseURL != "" || (*cfgPath == "" && os.Getenv("FLAPBOARD_URL") != "") {
		c, err := newClientWithStderr(*baseURL, *token, "", stderr)
		if err != nil {
			return err
		}
		var out map[string]any
		if err := c.doJSON(http.MethodPost, "/v1/admin/reindex", nil, "", &out); err != nil {
			return err
		}
		if *asJSON {
			return writeIndentedJSON(stdout, out)
		}
		_, _ = fmt.Fprintf(stdout, "Reindexed %.0f tickets (epoch %v)\n", out["tickets"], out["epoch"])
		return nil
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return err
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		return err
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer func() { _ = idx.Close() }()

	projects, err := st.ListProjects()
	if err != nil {
		return err
	}
	bundles, err := st.LoadAll()
	if err != nil {
		return err
	}
	epoch, count, err := idx.Rebuild(projects, bundles)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, map[string]any{"epoch": epoch, "tickets": count})
	}
	_, _ = fmt.Fprintf(stdout, "Reindexed %d tickets (epoch %s)\n", count, epoch)
	return nil
}

func cmdSeedDemo(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("seed-demo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	storeDirOverride := fs.String("store-dir", "", "override canonical store directory")
	dbPathOverride := fs.String("db-path", "", "override ephemeral SQLite DB path")
	initIfMissing := fs.Bool("init-if-missing", false, "initialize config and dev store if config file does not exist")
	profile := fs.String("profile", "demo", "demo dataset profile: demo or stress")
	atFlag := fs.String("at", "", "reference time for seeded timestamps (RFC 3339); default is now")
	if err := fs.Parse(args); err != nil {
		return err
	}
	switch *profile {
	case "demo", "stress":
	default:
		return fmt.Errorf("seed-demo: unknown --profile %q (want demo or stress)", *profile)
	}
	var seedAt *time.Time
	if *atFlag != "" {
		parsed, err := time.Parse(time.RFC3339, *atFlag)
		if err != nil {
			return fmt.Errorf("seed-demo: invalid --at %q: %w", *atFlag, err)
		}
		seedAt = &parsed
	}

	resolvedCfg := *cfgPath
	if resolvedCfg == "" {
		var err error
		resolvedCfg, err = config.DefaultConfigPath()
		if err != nil {
			return err
		}
	}

	if *initIfMissing {
		if _, err := os.Stat(resolvedCfg); os.IsNotExist(err) {
			absCfg, err := filepath.Abs(resolvedCfg)
			if err != nil {
				return err
			}
			base := filepath.Dir(absCfg)
			initStore := *storeDirOverride
			if initStore == "" {
				initStore = filepath.Join(base, "store")
			}
			initDB := *dbPathOverride
			if initDB == "" {
				initDB = filepath.Join(base, "flapboard.db")
			}
			if _, _, _, err := config.Init(absCfg, initStore, initDB, config.DefaultBindAddr); err != nil {
				return err
			}
		}
	}

	cfg, err := config.Load(resolvedCfg)
	if err != nil {
		return err
	}
	if *storeDirOverride != "" {
		cfg.StoreDir = *storeDirOverride
	}
	if *dbPathOverride != "" {
		cfg.DBPath = *dbPathOverride
	}

	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		return err
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		_ = idx.Close()
		return err
	}
	defer func() { _ = h.Close() }()

	var seedErr error
	switch {
	case *profile == "stress" && seedAt != nil:
		seedErr = demo.SeedStressAt(h, *seedAt)
	case *profile == "stress":
		seedErr = demo.SeedStress(h)
	case seedAt != nil:
		seedErr = demo.SeedAt(h, *seedAt)
	default:
		seedErr = demo.Seed(h)
	}
	if seedErr != nil {
		return seedErr
	}

	projects, err := st.ListProjects()
	if err != nil {
		return err
	}
	tickets, err := h.ListTickets(index.ListFilter{})
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "Seeded demo dataset in %s (%d projects, %d tickets)\n", cfg.StoreDir, len(projects), len(tickets))
	return nil
}

type doctorCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// doctorRepair returns the concrete repair command for a failing doctor check.
// detail is the check's detail string (often a path or URL) and is used to make
// the command context-specific where possible.
func doctorRepair(name string, err error, detail string) string {
	msg := err.Error()
	switch {
	case name == "config":
		return "flapboard init (or fix the path passed to --config)"
	case name == "store":
		return "mkdir -p " + detail + " && flapboard init"
	case name == "tokens" || name == "token":
		return "export FLAPBOARD_TOKEN_FILE=~/.config/flapboard/token  (create it with: flapboard init)"
	case name == "token-perms":
		path := strings.TrimSpace(strings.SplitN(msg, " has mode", 2)[0])
		return "chmod 0600 " + path
	case name == "sqlite" || name == "sqlite+fts5":
		return "flapboard reindex"
	case strings.HasPrefix(name, "bind_addr"):
		return "stop the process using that port, or change bind_addr in config.yaml, then run: flapboard serve"
	case name == "client_url":
		return "flapboard doctor --client --url http://" + config.DefaultBindAddr + "  (or set client_url in config.yaml)"
	case name == "health" && strings.Contains(msg, "401"):
		return "the hub or proxy rejected the request (401): pass the caller/proxy token via FLAPBOARD_TOKEN (or FLAPBOARD_TOKEN_FILE) or proxy auth, then rerun: flapboard doctor --client"
	case name == "health":
		return "flapboard serve  (run on the hub host), or point at the right hub with --url / FLAPBOARD_URL"
	case name == "auth":
		return "export FLAPBOARD_TOKEN_FILE=<token path>, or ask the hub owner for a valid token; then rerun: flapboard doctor --client"
	}
	return "flapboard doctor --json  (see the detail for this check)"
}

// doctorMode is the pure mode-detection step: it picks "client" or "server".
func doctorMode(forceClient, forceServer bool, flagURL, envURL string, cfg *config.Config) (string, error) {
	switch {
	case forceClient && forceServer:
		return "", errors.New("--client and --server are mutually exclusive")
	case forceServer:
		return "server", nil
	case forceClient:
		return "client", nil
	case strings.TrimSpace(flagURL) != "" || strings.TrimSpace(envURL) != "":
		return "client", nil
	case cfg != nil && strings.TrimSpace(cfg.ClientURL) != "" && strings.TrimSpace(cfg.StoreDir) == "":
		return "client", nil
	}
	return "server", nil
}

func cmdDoctor(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("config", "", "path to config.yaml")
	forceClient := fs.Bool("client", false, "force remote hub client checks")
	forceServer := fs.Bool("server", false, "force local hub server checks")
	flagURL := fs.String("url", "", "remote hub URL (client mode)")
	flagToken := fs.String("token", "", "bearer token (client mode)")
	asJSON := fs.Bool("json", false, "output JSON check summary")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *forceClient && *forceServer {
		return errors.New("--client and --server are mutually exclusive")
	}

	envURL := strings.TrimSpace(os.Getenv("FLAPBOARD_URL"))
	cfg, cfgErr := config.Load(*cfgPath)
	var cfgForMode *config.Config
	if cfgErr == nil {
		cfgForMode = cfg
	}
	mode, err := doctorMode(*forceClient, *forceServer, *flagURL, envURL, cfgForMode)
	if err != nil {
		return err
	}

	checks := []doctorCheck{}
	okAll := true
	check := func(name string, err error, detail string) {
		c := doctorCheck{Name: name, OK: err == nil, Detail: detail}
		if err != nil {
			okAll = false
			c.Detail = err.Error()
			c.Hint = doctorRepair(name, err, detail)
		}
		checks = append(checks, c)
	}
	finish := func() error {
		if *asJSON {
			if err := writeIndentedJSON(stdout, map[string]any{"ok": okAll, "mode": mode, "checks": checks}); err != nil {
				return err
			}
		} else {
			for _, c := range checks {
				if c.OK {
					_, _ = fmt.Fprintf(stdout, "✓ %-14s %s\n", c.Name, c.Detail)
				} else {
					_, _ = fmt.Fprintf(stdout, "✗ %-14s %s\n    fix: %s\n", c.Name, c.Detail, c.Hint)
				}
			}
		}
		if !okAll {
			return errors.New("doctor found issues")
		}
		return nil
	}

	if mode == "client" {
		doctorClientChecks(check, stderr, cfg, cfgErr, *cfgPath, *flagURL, *flagToken, envURL)
		return finish()
	}

	check("config", cfgErr, "loaded")
	if cfgErr != nil {
		return finish()
	}

	// Check store directory.
	info, err := os.Stat(cfg.StoreDir)
	if err == nil && !info.IsDir() {
		err = fmt.Errorf("%s is not a directory", cfg.StoreDir)
	}
	check("store", err, cfg.StoreDir)

	// Check tokens and file permissions.
	tokens, err := cfg.ResolveTokens()
	if err == nil && len(tokens) == 0 {
		err = errors.New("no bearer tokens configured")
	}
	check("tokens", err, fmt.Sprintf("%d configured", len(tokens)))
	if err == nil {
		if stale := unmatchedLocalTokenFiles(tokens, *cfgPath); len(stale) > 0 {
			check("token-files", nil, "warning: local token file(s) hold a token that matches no active hub token and may be retired: "+strings.Join(stale, ", ")+"; remove them or update them to an active token")
		}
	}
	if err == nil {
		for _, entry := range cfg.Tokens {
			if entry.Scoped() {
				name := entry.Name
				if name == "" {
					name = "(unnamed)"
				}
				check("token-scope", nil, fmt.Sprintf("%s bound to %s", name, strings.Join(entry.BoundProjects(), ", ")))
			}
		}
	}
	for _, entry := range cfg.Tokens {
		if entry.File != "" {
			if fi, serr := os.Stat(entry.File); serr == nil {
				if fi.Mode().Perm()&0o077 != 0 {
					check("token-perms", fmt.Errorf("%s has mode %o (expected 0600)", entry.File, fi.Mode().Perm()), "")
				}
			}
		}
	}

	// Check SQLite + FTS5.
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		check("sqlite", err, "")
	} else {
		defer func() { _ = idx.Close() }()
		ftsErr := idx.CheckFTS5()
		n, _ := idx.TicketCount()
		check("sqlite+fts5", ftsErr, fmt.Sprintf("%s (tickets=%d, epoch=%s)", cfg.DBPath, n, idx.Epoch()))
	}

	// Check bind address availability or running flapboard health.
	bindAddrs := cfg.EffectiveBindAddrs()
	for i, addr := range bindAddrs {
		bindDetail, bindErr := checkBindAddr(addr)
		label := "bind_addr"
		if len(bindAddrs) > 1 {
			label = fmt.Sprintf("bind_addr[%d]", i)
		}
		check(label, bindErr, bindDetail)
	}

	return finish()
}

func doctorClientChecks(check func(string, error, string), stderr io.Writer, cfg *config.Config, cfgErr error, cfgPath, flagURL, flagToken, envURL string) {
	// config
	switch {
	case cfgErr == nil:
		check("config", nil, "loaded")
	case cfgPath == "" && errors.Is(cfgErr, os.ErrNotExist):
		check("config", nil, "default (not found)")
		cfg = nil
	default:
		check("config", cfgErr, "")
		cfg = nil
	}

	// client_url
	baseURL := strings.TrimSpace(flagURL)
	if baseURL == "" {
		baseURL = envURL
	}
	if baseURL == "" && cfg != nil {
		baseURL = strings.TrimSpace(cfg.ClientURL)
	}
	if baseURL == "" {
		baseURL = "http://" + config.DefaultBindAddr
	}
	baseURL = strings.TrimRight(baseURL, "/")
	var urlErr error
	if u, err := url.ParseRequestURI(baseURL); err != nil {
		urlErr = fmt.Errorf("invalid client_url %q: %w", baseURL, err)
	} else if u.Scheme == "" || u.Host == "" {
		urlErr = fmt.Errorf("invalid client_url %q: missing scheme or host", baseURL)
	}
	check("client_url", urlErr, baseURL)

	// token
	authRes, tokErr := resolveClientAuth(flagToken, cfgPath, cfg, true)
	if tokErr == nil && authRes.warning != "" && stderr != nil {
		_, _ = fmt.Fprintln(stderr, authRes.warning)
	}
	check("token", tokErr, authRes.source)
	callerProj := resolveClientCallerProject("", strings.TrimSpace(os.Getenv("FLAPBOARD_ACTOR")), cfg, authRes.proxy)
	if callerProj != "" {
		check("caller_project", nil, callerProj)
	}

	hc := &http.Client{Timeout: 5 * time.Second}
	get := func(path, tok string) (*http.Response, error) {
		req, err := http.NewRequest(http.MethodGet, baseURL+path, nil)
		if err != nil {
			return nil, err
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		if callerProj != "" {
			req.Header.Set("X-Caller-Project", callerProj)
		}
		return hc.Do(req)
	}

	// health
	if urlErr != nil {
		check("health", errors.New("skipped: client_url invalid"), "")
	} else {
		// Send the resolved token on health too, so token-gated proxies that
		// require Authorization on every route (e.g. yolo-jail) let the probe through.
		healthTok := ""
		if tokErr == nil && authRes.token != "" {
			healthTok = authRes.token
		}
		resp, err := get("/v1/health", healthTok)
		if err == nil {
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				err = fmt.Errorf("unexpected status %s%s", resp.Status, rejectedTokenNote(resp.StatusCode, authRes.path))
			} else {
				var body map[string]any
				if derr := json.NewDecoder(resp.Body).Decode(&body); derr != nil {
					err = fmt.Errorf("invalid health JSON: %w", derr)
				} else if epoch, ok := body["epoch"].(string); ok && epoch != "" {
					check("health", nil, "200 OK (epoch="+epoch+")")
					goto auth
				} else {
					check("health", nil, "200 OK")
					goto auth
				}
			}
		}
		check("health", err, "")
	}
auth:
	if urlErr != nil {
		check("auth", errors.New("skipped: client_url invalid"), "")
		return
	}
	if tokErr != nil {
		check("auth", tokErr, "")
		return
	}
	if !authRes.proxy && authRes.token == "" {
		check("auth", errors.New("no bearer token available (set FLAPBOARD_TOKEN_FILE, create ~/.config/flapboard/token, or set FLAPBOARD_AUTH=proxy)"), "")
		return
	}
	resp, err := get("/v1/projects", authRes.token)
	if err != nil {
		check("auth", err, "")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		check("auth", fmt.Errorf("unexpected status %s%s", resp.Status, rejectedTokenNote(resp.StatusCode, authRes.path)), "")
		return
	}
	var body struct {
		Projects []json.RawMessage `json:"projects"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		check("auth", fmt.Errorf("invalid projects JSON: %w", err), "")
		return
	}
	if authRes.proxy {
		check("auth", nil, fmt.Sprintf("ok (%d projects, proxy auth)", len(body.Projects)))
	} else {
		check("auth", nil, fmt.Sprintf("ok (%d projects)", len(body.Projects)))
		// Only compare local token files after the hub accepted the selected token, so a
		// rejected selected token never flags a valid fallback file as retired.
		if stale := staleTokenFiles(authRes.token, authRes.path, cfgPath); len(stale) > 0 {
			check("token-files", nil, "warning: token file(s) hold a different token than the hub-accepted active token and may be retired: "+strings.Join(stale, ", ")+"; remove them or point FLAPBOARD_TOKEN_FILE at the active one")
		}
	}
}

func checkBindAddr(bindAddr string) (string, error) {
	ln, listenErr := net.Listen("tcp", bindAddr)
	if listenErr == nil {
		_ = ln.Close()
		return fmt.Sprintf("bind_addr available (%s)", bindAddr), nil
	}

	probeAddr := bindAddr
	if host, port, err := net.SplitHostPort(bindAddr); err == nil {
		switch host {
		case "", "0.0.0.0":
			probeAddr = net.JoinHostPort("127.0.0.1", port)
		case "::":
			probeAddr = net.JoinHostPort("::1", port)
		}
	}

	probeURL := fmt.Sprintf("http://%s/v1/health", probeAddr)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, getErr := client.Get(probeURL)
	if getErr != nil {
		return "", fmt.Errorf("port collision on %s: listener already bound (%v) and GET %s failed (%v) — stop the conflicting process or change bind_addr in config.yaml", bindAddr, listenErr, probeURL, getErr)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("port collision on %s: another service answered GET %s with HTTP %d — stop the conflicting process or change bind_addr in config.yaml", bindAddr, probeURL, resp.StatusCode)
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return "", fmt.Errorf("port collision on %s: failed reading GET %s response (%v) — stop the conflicting process or change bind_addr in config.yaml", bindAddr, probeURL, readErr)
	}

	var health struct {
		Epoch string `json:"epoch"`
	}
	if err := json.Unmarshal(body, &health); err != nil {
		return "", fmt.Errorf("port collision on %s: GET %s returned invalid JSON (%v) — stop the conflicting process or change bind_addr in config.yaml", bindAddr, probeURL, err)
	}
	if strings.TrimSpace(health.Epoch) == "" {
		return "", fmt.Errorf("port collision on %s: GET %s JSON missing non-empty \"epoch\" field — stop the conflicting process or change bind_addr in config.yaml", bindAddr, probeURL)
	}

	return fmt.Sprintf("flapboard already running (%s, epoch=%s)", bindAddr, health.Epoch), nil
}

func cmdFile(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("file", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	project := fs.String("project", "", "managed project slug (optional; omit for untargeted siding)")
	siding := fs.String("siding", "", "unadopted/external siding source slug (auto-creates a siding; mutually exclusive with --project)")
	external := fs.String("external", "", "alias for --siding")
	repo := fs.String("repo", "", "optional upstream repo/URL when auto-creating a --siding source")
	kind := fs.String("kind", "", "ticket kind (default project's first allowed kind)")
	title := fs.String("title", "", "ticket title (required)")
	slug := fs.String("slug", "", "optional short kebab-case slug (e.g. fts5-hyphen-queries)")
	body := fs.String("body", "", "ticket Markdown body")
	bodyFile := fs.String("body-file", "", "read body from file ('-' for stdin)")
	priority := fs.String("priority", "normal", "priority / queue rate (low|normal|high|urgent)")
	severity := fs.String("severity", "", "optional impact severity (papercut|minor|major|blocker)")
	idemKey := fs.String("idempotency-key", "", "optional Idempotency-Key header")
	force := fs.Bool("force", false, "skip automatic pre-file duplicate/project check")
	requestType := fs.String("request", "", "file a human request of type decision|approval|action (POST /v1/requests; managed project only)")
	humanRank := fs.Int64("human-rank", 0, "optional Needs You rank integer (lower sorts first within a priority; omitted leaves the ticket unranked)")
	asJSON := fs.Bool("json", false, "output JSON")
	var labels, topics, dependsOn, ctxPairs stringSlice
	fs.Var(&labels, "label", "label (repeatable)")
	fs.Var(&topics, "topic", "cross-project topic/channel (repeatable)")
	fs.Var(&dependsOn, "depends-on", "blocker ticket ID this ticket depends on (repeatable)")
	fs.Var(&dependsOn, "blocked-by", "alias for --depends-on (repeatable)")
	fs.Var(&ctxPairs, "context", "context key=val (repeatable)")
	applyWatchOn := registerFileWatchOn(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	var bodySet, bodyFileSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "body":
			bodySet = true
		case "body-file":
			bodyFileSet = true
		}
	})
	if strings.TrimSpace(*siding) != "" && strings.TrimSpace(*external) != "" {
		return errors.New("cannot pass both --siding and --external")
	}
	sidingSource := strings.TrimSpace(*siding)
	if sidingSource == "" {
		sidingSource = strings.TrimSpace(*external)
	}
	if strings.TrimSpace(*project) != "" && sidingSource != "" {
		return errors.New("cannot pass both --project and --siding/--external")
	}
	requestSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "request" {
			requestSet = true
		}
	})
	reqType := strings.TrimSpace(*requestType)
	if requestSet && reqType == "" {
		return errors.New("--request requires a type: decision|approval|action")
	}
	if reqType != "" {
		if err := model.ValidateRequestType(reqType); err != nil {
			return err
		}
		if sidingSource != "" {
			return errors.New("--request cannot be combined with --siding/--external: requests belong to a managed project")
		}
	}

	var bodyText string
	var err error
	if !bodySet && !bodyFileSet && !isTerminalReader(stdin) {
		bodyText, err = readStdinBody(stdin)
	} else {
		bodyText, err = resolveBody(*body, *bodyFile, stdin)
	}
	if err != nil {
		return err
	}
	ctxMap, err := parseContextPairs(ctxPairs)
	if err != nil {
		return err
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	targetProject := strings.TrimSpace(*project)
	extSource := sidingSource
	if reqType == "" && !*force && strings.TrimSpace(*idemKey) == "" && strings.TrimSpace(*title) != "" {
		if err := preflightFileCheck(c, targetProject, extSource, *title, stderr); err != nil {
			return err
		}
	}
	payload := map[string]any{
		"project":  targetProject,
		"kind":     *kind,
		"title":    *title,
		"slug":     *slug,
		"body":     bodyText,
		"priority": *priority,
		"severity": *severity,
		"labels":   []string(labels),
		"topics":   []string(topics),
		"context":  ctxMap,
	}
	if len(dependsOn) > 0 {
		payload["depends_on"] = []string(dependsOn)
	}
	if err := applyWatchOn(payload, extSource != ""); err != nil {
		return err
	}
	if humanRankSet(fs) {
		payload["human_rank"] = *humanRank
	}
	if extSource != "" {
		payload["project"] = extSource
		payload["board_type"] = model.BoardTypeExternal
		if r := strings.TrimSpace(*repo); r != "" {
			payload["repo"] = r
		}
	}
	route := "/v1/tickets"
	if reqType != "" {
		payload["type"] = reqType
		route = "/v1/requests"
	}
	var out map[string]any
	if err := c.doJSON(http.MethodPost, route, payload, *idemKey, &out); err != nil {
		if reqType != "" {
			return dedicatedRouteSkewError(err, "POST "+route)
		}
		return err
	}
	if !*asJSON && strings.TrimSpace(*slug) != "" {
		if returnedSlug, _ := out["slug"].(string); returnedSlug != "" {
			wantNorm := strings.Trim(strings.ToLower(strings.TrimSpace(*slug)), "-")
			if returnedSlug != wantNorm {
				_, _ = fmt.Fprintf(stderr, "note: explicit --slug %q was normalized to %q\n", *slug, returnedSlug)
			}
		}
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	_, _ = fmt.Fprintln(stdout, out["display_id"])
	if id, _ := out["display_id"].(string); id != "" {
		_, _ = fmt.Fprintf(stderr, "next: flapboard watch --ticket %s --once --json\n", id)
	}
	return nil
}

// requestSummary renders a request's type and derived latest outcome, e.g. "approval, latest: granted".
func requestSummary(t model.Ticket) string {
	if t.Request == nil {
		return ""
	}
	if t.Request.LatestOutcome == "" {
		return t.Request.Type + ", no response yet"
	}
	return t.Request.Type + ", latest: " + t.Request.LatestOutcome
}

// humanRankSet reports whether --human-rank was passed explicitly, so an absent flag omits the JSON key.
func humanRankSet(fs *flag.FlagSet) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "human-rank" {
			set = true
		}
	})
	return set
}

// listTicketRow is one ticket row from a list or queue read, with the server's display ID.
type listTicketRow struct {
	model.Ticket
	DisplayID string `json:"display_id"`
}

// writeRequestRows prints request rows in the order the server returned them: the shared Needs You
// queue order (priority, human_rank, created_at, id). The client never reorders them.
func writeRequestRows(stdout io.Writer, rows []listTicketRow) error {
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TICKET\tSTATUS\tKIND\tPRIORITY\tTITLE")
	for _, tk := range rows {
		title := tk.Title
		if tk.Request != nil {
			title += " [request: " + requestSummary(tk.Ticket) + "]"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", tk.DisplayID, tk.Status, tk.Kind, tk.Priority, title)
	}
	return tw.Flush()
}

// runAttentionHuman prints the Needs You queue from GET /v1/attention?human=1. The server owns the
// selection, visibility and order; an optional project only narrows the set.
func runAttentionHuman(baseURL, token, project string, asJSON bool, stdout, stderr io.Writer) error {
	c, err := newClientWithStderr(baseURL, token, "", stderr)
	if err != nil {
		return err
	}
	q := url.Values{}
	q.Set("human", "1")
	if project != "" {
		q.Set("project", project)
	}
	var resp struct {
		NeedsYou []listTicketRow `json:"needs_you"`
	}
	if err := c.doJSON(http.MethodGet, "/v1/attention?"+q.Encode(), nil, "", &resp); err != nil {
		return dedicatedRouteSkewError(err, "GET /v1/attention?human=1")
	}
	if asJSON {
		return writeIndentedJSON(stdout, resp)
	}
	if len(resp.NeedsYou) == 0 {
		_, _ = fmt.Fprintln(stdout, "no Needs You requests")
		return nil
	}
	return writeRequestRows(stdout, resp.NeedsYou)
}

// dedicatedRouteSkewError maps a plain 404 (no error code) from a dedicated request route to a
// version-skew error. The ordinary routes are never tried as a fallback.
func dedicatedRouteSkewError(err error, route string) error {
	var se *httpStatusError
	if errors.As(err, &se) && se.statusCode == http.StatusNotFound && se.code == "" {
		return fmt.Errorf("%s returned 404 (client/server version skew): upgrade the flapboard hub server to a release that supports this route; nothing was written", route)
	}
	return err
}

func cmdFeedback(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("feedback", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	kind := fs.String("kind", "idea", "ticket kind (e.g. bug, feature, idea, question)")
	title := fs.String("title", "", "feedback title (required)")
	body := fs.String("body", "", "feedback Markdown body")
	bodyFile := fs.String("body-file", "", "read body from file ('-' for stdin)")
	priority := fs.String("priority", "normal", "priority / queue rate (low|normal|high|urgent)")
	severity := fs.String("severity", "", "optional impact severity (papercut|minor|major|blocker)")
	idemKey := fs.String("idempotency-key", "", "optional Idempotency-Key header")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	titleTrimmed := strings.TrimSpace(*title)
	if titleTrimmed == "" {
		return errors.New("--title is required")
	}
	bodyText, err := resolveBody(*body, *bodyFile, stdin)
	if err != nil {
		return err
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}

	payload := map[string]any{
		"project":    hub.SelfFeedbackProject,
		"board_type": model.BoardTypeExternal,
		"repo":       hub.SelfFeedbackRepo,
		"kind":       strings.TrimSpace(*kind),
		"title":      titleTrimmed,
		"body":       bodyText,
		"priority":   *priority,
		"severity":   *severity,
	}
	var out map[string]any
	if err := c.doJSON(http.MethodPost, "/v1/tickets", payload, *idemKey, &out); err != nil {
		return err
	}

	displayID, _ := out["display_id"].(string)
	reviewURL := c.baseURL + "/tickets/" + displayID
	githubURL := githubsync.PrefilledIssueURL(hub.SelfFeedbackRepo, titleTrimmed, bodyText)

	if *asJSON {
		out["review_url"] = reviewURL
		out["github_fallback_url"] = githubURL
		return writeIndentedJSON(stdout, out)
	}
	_, _ = fmt.Fprintf(stdout, "Filed %s in %s (%s)\n", displayID, hub.SelfFeedbackProject, hub.SelfFeedbackRepo)
	_, _ = fmt.Fprintf(stdout, "Review & upstream in Web UI: %s\n", reviewURL)
	_, _ = fmt.Fprintf(stdout, "Pre-filled GitHub issue URL: %s\n", githubURL)
	return nil
}

var preflightStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true,
	"that": true, "this": true, "when": true, "into": true, "does": true,
	"not": true, "should": true, "add": true, "fix": true, "bug": true,
	"support": true, "update": true, "make": true, "use": true, "using": true,
	"error": true, "fail": true, "fails": true, "issue": true, "need": true,
	"allow": true, "after": true, "before": true, "without": true, "only": true,
	"via": true, "new": true, "all": true, "are": true, "but": true, "can": true,
	"has": true, "have": true, "its": true, "too": true, "per": true,
}

func extractSearchKeywords(text string) []string {
	var out []string
	seen := make(map[string]bool)
	fields := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_')
	})
	for _, tok := range fields {
		tok = strings.Trim(tok, "-_")
		if len(tok) < 3 || preflightStopwords[tok] || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
		if len(out) >= 6 {
			break
		}
	}
	return out
}

func matchedKeywords(text string, keywords []string) []string {
	lower := strings.ToLower(text)
	var matched []string
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			matched = append(matched, kw)
		}
	}
	return matched
}

func matchProjectReason(p model.ProjectSummary, extSource string, keywords []string) string {
	extLower := strings.ToLower(extSource)
	if extLower != "" {
		slugLower := strings.ToLower(p.Slug)
		if strings.Contains(slugLower, extLower) || strings.Contains(extLower, slugLower) {
			return fmt.Sprintf("slug matches %q", extSource)
		}
		if strings.Contains(strings.ToLower(p.DisplayName), extLower) {
			return fmt.Sprintf("name matches %q", extSource)
		}
		for _, kw := range p.Keywords {
			if strings.Contains(strings.ToLower(kw), extLower) {
				return fmt.Sprintf("keyword matches %q", extSource)
			}
		}
		return ""
	}
	if p.EffectiveType() != model.BoardTypeManaged {
		return ""
	}
	var reasons []string
	for _, kw := range keywords {
		switch {
		case p.Slug == kw:
			reasons = append(reasons, fmt.Sprintf("slug %q", kw))
		case slices.Contains(p.Keywords, kw):
			reasons = append(reasons, fmt.Sprintf("keyword %q", kw))
		}
	}
	return strings.Join(reasons, ", ")
}

func preflightFileCheck(c *apiClient, targetProject, extSource, title string, stderr io.Writer) error {
	keywords := extractSearchKeywords(title)
	if len(keywords) == 0 && extSource == "" {
		return nil
	}

	type scoredResult struct {
		res     model.SearchResult
		matched []string
	}
	var matchedTickets []scoredResult
	var resolvedTickets []scoredResult
	if len(keywords) > 0 {
		q := url.Values{}
		q.Set("q", strings.Join(keywords, " OR "))
		q.Set("limit", "10")
		if targetProject != "" {
			q.Set("project", targetProject)
		} else if extSource != "" {
			q.Set("type", model.BoardTypeExternal)
		} else {
			q.Set("type", model.BoardTypeManaged)
		}
		var searchResp struct {
			Results []model.SearchResult `json:"results"`
		}
		if err := c.doJSON(http.MethodGet, "/v1/search?"+q.Encode(), nil, "", &searchResp); err == nil {
			minOverlap := 2
			if len(keywords) == 1 {
				minOverlap = 1
			}
			var openHits, resolvedHits []scoredResult
			for _, r := range searchResp.Results {
				matched := matchedKeywords(r.Ticket.Title+" "+r.Ticket.Slug, keywords)
				if len(matched) < minOverlap {
					continue
				}
				if model.IsTerminalStatus(r.Ticket.Status) {
					resolvedHits = append(resolvedHits, scoredResult{res: r, matched: matched})
					continue
				}
				openHits = append(openHits, scoredResult{res: r, matched: matched})
			}
			byOverlapDesc := func(a, b scoredResult) int {
				return len(b.matched) - len(a.matched)
			}
			slices.SortStableFunc(openHits, byOverlapDesc)
			slices.SortStableFunc(resolvedHits, byOverlapDesc)
			for i, h := range openHits {
				if i >= 5 {
					break
				}
				matchedTickets = append(matchedTickets, h)
			}
			for i, h := range resolvedHits {
				if i >= 3 {
					break
				}
				resolvedTickets = append(resolvedTickets, h)
			}
		}
	}

	type projectMatch struct {
		proj   model.ProjectSummary
		reason string
	}
	var matchedProjects []projectMatch
	var hubIgnoresFileFilter bool
	if targetProject == "" {
		var projResp struct {
			Projects []model.ProjectSummary `json:"projects"`
			CanFile  bool                   `json:"can_file"`
		}
		if err := c.doJSON(http.MethodGet, "/v1/projects?can_file=true", nil, "", &projResp); err == nil {
			hubIgnoresFileFilter = !projResp.CanFile
			extLower := strings.ToLower(extSource)
			for _, p := range projResp.Projects {
				if p.Slug == model.InboxProject {
					continue
				}
				// When filing --external <source>, don't flag the exact existing external board itself
				// (existing tickets on it are already checked above).
				if extLower != "" && p.Slug == extLower && p.EffectiveType() == model.BoardTypeExternal {
					continue
				}
				if reason := matchProjectReason(p, extSource, keywords); reason != "" {
					matchedProjects = append(matchedProjects, projectMatch{proj: p, reason: reason})
					if len(matchedProjects) >= 5 {
						break
					}
				}
			}
		}
	}

	if len(matchedTickets) == 0 && len(matchedProjects) == 0 {
		if len(resolvedTickets) > 0 {
			_, _ = fmt.Fprintln(stderr, "note: related resolved/closed tickets (not blocking):")
			for _, m := range resolvedTickets {
				_, _ = fmt.Fprintf(stderr, "  %-36s  [%-11s]  %s  (matched: %s)\n", m.res.DisplayID, m.res.Ticket.Status, m.res.Ticket.Title, strings.Join(m.matched, ", "))
			}
		}
		return nil
	}

	_, _ = fmt.Fprintln(stderr, "pre-file check found related existing tickets or projects:")
	if len(matchedTickets) > 0 {
		_, _ = fmt.Fprintln(stderr, "\nRelated tickets:")
		for _, m := range matchedTickets {
			_, _ = fmt.Fprintf(stderr, "  %-36s  [%-11s]  %s  (matched: %s)\n", m.res.DisplayID, m.res.Ticket.Status, m.res.Ticket.Title, strings.Join(m.matched, ", "))
		}
	}
	if len(matchedProjects) > 0 {
		_, _ = fmt.Fprintln(stderr, "\nMatching projects:")
		if hubIgnoresFileFilter {
			_, _ = fmt.Fprintln(stderr, "note: this hub does not filter suggestions by filing permission; a suggested project may refuse the ticket")
		}
		for _, m := range matchedProjects {
			_, _ = fmt.Fprintf(stderr, "  %-24s  (%s)  %s  (matched: %s)\n", m.proj.Slug, m.proj.EffectiveType(), m.proj.Description, m.reason)
		}
	}
	_, _ = fmt.Fprintln(stderr, "\nNext steps:")
	if len(matchedTickets) > 0 {
		_, _ = fmt.Fprintf(stderr, "  • Comment on an existing ticket instead:  flapboard comment %s --body \"...\" --as <actor>\n", matchedTickets[0].res.Ticket.ID)
	}
	if len(matchedProjects) > 0 && targetProject == "" {
		if matchedProjects[0].proj.EffectiveType() == model.BoardTypeManaged {
			_, _ = fmt.Fprintf(stderr, "  • File directly into matching project:    flapboard file --project %s ...\n", matchedProjects[0].proj.Slug)
		} else {
			_, _ = fmt.Fprintf(stderr, "  • Reuse existing external source:         flapboard file --external %s ...\n", matchedProjects[0].proj.Slug)
		}
	}
	_, _ = fmt.Fprintln(stderr, "  • File a new ticket anyway:               re-run with --force")
	return errors.New("pre-file check found related tickets or projects; inspect them or re-run with --force")
}

func cmdComment(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) > 0 && (args[0] == "resolve" || args[0] == "reopen") {
		return cmdCommentResolve(args[0] == "resolve", args[1:], stdout, stderr)
	}
	usage := "usage: flapboard comment <id> [--reply-to <cid> | --edit <cid>] --body <text>"
	id, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("comment", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity")
	replyTo := fs.String("reply-to", "", "parent comment ID to reply to (e.g. c1)")
	editCID := fs.String("edit", "", "edit an existing comment's body in place (e.g. c1)")
	var toTargets stringSlice
	fs.Var(&toTargets, "to", "target project(s) for explicit attention (repeatable; inline @project tags in body also work)")
	body := fs.String("body", "", "comment Markdown body")
	bodyFile := fs.String("body-file", "", "read body from file ('-' for stdin)")
	noWatch := fs.Bool("no-watch", false, "do not auto-add actor to ticket watchers")
	public := fs.Bool("public", false, "queue a public reply on a GitHub-sourced ticket (requires Web UI approval)")
	closeIssue := fs.Bool("close-issue", false, "propose closing the linked GitHub issue when this public draft is approved")
	responseOutcome := fs.String("response", "", "record a response to a human request: answered|granted|refused|changes_requested|completed|declined (POST /v1/tickets/{id}/responses; needs --respondent)")
	keepOpen := fs.Bool("keep-open", false, "with --response, leave the ticket's status unchanged instead of resolving or wontfixing it")
	respondent := fs.String("respondent", "", "who answered, as free text (required with --response)")
	revisionToken := fs.String("revision", "", "revision token from show, so the reply or --response records that you read the ticket (POST /v1/tickets/{id}/comment-revision, or /response-revision with --response)")
	idemKey := fs.String("idempotency-key", "", "optional Idempotency-Key header")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	closeIssueSet := false
	responseSet, respondentSet, keepOpenSet := false, false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "response":
			responseSet = true
		case "respondent":
			respondentSet = true
		case "keep-open":
			keepOpenSet = true
		}
	})
	respOutcome := strings.TrimSpace(*responseOutcome)
	respondentName := strings.TrimSpace(*respondent)
	if responseSet && respOutcome == "" {
		return errors.New("--response requires an outcome: answered|granted|refused|changes_requested|completed|declined")
	}
	if keepOpenSet && respOutcome == "" {
		return errors.New("--keep-open requires --response")
	}
	if respondentSet && respondentName == "" {
		return errors.New("--respondent must not be empty")
	}
	if respOutcome != "" {
		if respondentName == "" {
			return errors.New("--response requires --respondent")
		}
		if *editCID != "" || *public || *closeIssue {
			return errors.New("--response cannot be combined with --edit, --public or --close-issue")
		}
	} else if respondentName != "" {
		return errors.New("--respondent requires --response")
	}
	revisionSet := false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "close-issue":
			closeIssueSet = true
		case "revision":
			revisionSet = true
		}
	})
	id, err = resolveSinglePositional(id, fs, "ticket ID is required", usage)
	if err != nil {
		return err
	}

	bodyText, err := resolveBody(*body, *bodyFile, stdin)
	if err != nil {
		return err
	}
	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	if cid := strings.TrimSpace(*editCID); cid != "" {
		if strings.TrimSpace(*replyTo) != "" || *public {
			return errors.New("--edit cannot be combined with --reply-to or --public")
		}
		patch := map[string]any{}
		if bodyText != "" || *body != "" || *bodyFile != "" {
			patch["body"] = bodyText
		}
		if closeIssueSet {
			patch["close_issue"] = *closeIssue
		}
		if len(patch) == 0 {
			return errors.New("--edit requires --body, --body-file, or --close-issue")
		}
		var out model.Comment
		if err := c.doJSON(http.MethodPatch, "/v1/tickets/"+url.PathEscape(id)+"/comments/"+url.PathEscape(cid), patch, *idemKey, &out); err != nil {
			return err
		}
		if *asJSON {
			return writeIndentedJSON(stdout, out)
		}
		_, _ = fmt.Fprintf(stdout, "comment %s updated on %s\n", out.ID, out.TicketID)
		return nil
	}
	if *closeIssue && !*public {
		return errors.New("--close-issue requires --public")
	}
	revToken := strings.TrimSpace(*revisionToken)
	if revisionSet && revToken == "" {
		return errors.New("--revision requires a revision token from flapboard show")
	}
	if revToken != "" && strings.TrimSpace(*editCID) != "" {
		return errors.New("--revision cannot be combined with --edit")
	}
	payload := map[string]any{"body": bodyText}
	if strings.TrimSpace(*replyTo) != "" {
		payload["parent_id"] = strings.TrimSpace(*replyTo)
	}
	if len(toTargets) > 0 {
		payload["to"] = []string(toTargets)
	}
	if *noWatch {
		payload["no_watch"] = true
	}
	if *public {
		payload["visibility"] = model.VisibilityPublic
	}
	if *closeIssue {
		payload["close_issue"] = true
	}
	if respOutcome != "" {
		payload["outcome"] = respOutcome
		payload["respondent"] = respondentName
		if *keepOpen {
			payload["keep_open"] = true
		}
	}
	if respOutcome != "" {
		route := "/v1/tickets/" + url.PathEscape(id) + "/responses"
		if revToken != "" {
			payload["revision"] = revToken
			route = "/v1/tickets/" + url.PathEscape(id) + "/response-revision"
		}
		var out model.Comment
		if err := c.doJSON(http.MethodPost, route, payload, *idemKey, &out); err != nil {
			return dedicatedRouteSkewError(err, "POST "+route)
		}
		if *asJSON {
			return writeIndentedJSON(stdout, out)
		}
		// Confirm from the response the hub returned: an idempotent replay keeps the original answer.
		gotOutcome, gotRespondent := respOutcome, respondentName
		if out.Response != nil {
			gotOutcome, gotRespondent = out.Response.Outcome, out.Response.Respondent
		}
		_, _ = fmt.Fprintf(stdout, "response %s recorded on %s (%s by %s)\n", out.ID, out.TicketID, gotOutcome, gotRespondent)
		return nil
	}
	if revToken != "" {
		payload["revision"] = revToken
		route := "/v1/tickets/" + url.PathEscape(id) + "/comment-revision"
		var out model.Comment
		if err := c.doJSON(http.MethodPost, route, payload, *idemKey, &out); err != nil {
			return dedicatedRouteSkewError(err, "POST "+route)
		}
		if *asJSON {
			return writeIndentedJSON(stdout, out)
		}
		_, _ = fmt.Fprintf(stdout, "comment %s added to %s (revision-bound)\n", out.ID, out.TicketID)
		return nil
	}
	var out model.Comment
	if err := c.doJSON(http.MethodPost, "/v1/tickets/"+url.PathEscape(id)+"/comments", payload, *idemKey, &out); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	if out.ParentID != "" {
		_, _ = fmt.Fprintf(stdout, "comment %s added to %s (reply to %s)\n", out.ID, out.TicketID, out.ParentID)
	} else {
		_, _ = fmt.Fprintf(stdout, "comment %s added to %s\n", out.ID, out.TicketID)
	}
	if out.ExternalState == model.ExternalStatePendingApproval {
		if out.CloseIssue {
			_, _ = fmt.Fprintf(stdout, "queued for human approval in the Flapboard Web UI (/outbox) (proposes closing GitHub issue)\n")
		} else {
			_, _ = fmt.Fprintf(stdout, "queued for human approval in the Flapboard Web UI (/outbox)\n")
		}
	}
	return nil
}

func cmdSurvey(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "pause":
			return cmdSurveyPause(args[1:], stdout, stderr)
		case "resume":
			return cmdSurveyResume(args[1:], stdout, stderr)
		case "publish":
			return cmdSurveyPublish(args[1:], stdout, stderr)
		case "skip":
			return cmdSurveySkip(args[1:], stdout, stderr)
		}
	}

	fs := flag.NewFlagSet("survey", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	project := fs.String("project", "", "host project board for the survey (defaults to project extracted from --as)")
	kind := fs.String("kind", "discussion", "ticket kind (default: discussion)")
	title := fs.String("title", "", "survey title (required)")
	slug := fs.String("slug", "", "custom short kebab-case slug")
	body := fs.String("body", "", "survey prompt body")
	bodyFile := fs.String("body-file", "", "read survey body from file ('-' for stdin)")
	priority := fs.String("priority", "normal", "priority: low|normal|high|urgent")
	toAll := fs.Bool("to-all", false, "target all adopted managed Concourse projects (excluding sender)")
	draft := fs.Bool("draft", false, "create survey as a draft (suppressed from attention and active list until published)")
	followUp := fs.String("follow-up", "", "parent survey ticket ID to follow up on (inherits non-excluded targets when no --to/--to-topic/--to-all is given)")
	idemKey := fs.String("idempotency-key", "", "idempotency key")
	asJSON := fs.Bool("json", false, "output JSON (includes ticket ID and resolved targets)")
	var targets, targetTopics, excluded, labels, topics stringSlice
	fs.Var(&targets, "to", "target project slug (repeatable or comma-separated)")
	fs.Var(&targetTopics, "to-topic", "target all adopted projects subscribed to this topic (repeatable)")
	fs.Var(&excluded, "exclude", "target project slug to exclude/skip (repeatable or comma-separated)")
	fs.Var(&labels, "label", "ticket label (repeatable)")
	fs.Var(&topics, "topic", "ticket topic (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*title) == "" {
		return errors.New("--title is required")
	}
	followUpID := strings.TrimSpace(*followUp)
	hasExplicitSelector := len(targets) > 0 || len(targetTopics) > 0 || *toAll
	if !hasExplicitSelector && followUpID == "" {
		return errors.New("at least one recipient selector is required: --to <project>, --to-topic <topic>, --to-all, or --follow-up <id>")
	}

	bodyText, err := resolveBody(*body, *bodyFile, stdin)
	if err != nil {
		return err
	}
	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}

	hostProject := strings.TrimSpace(*project)
	if hostProject == "" {
		hostProject = model.CanonicalProject(c.actor)
	}
	if hostProject == "" {
		return errors.New("--project is required when --as does not specify a project actor")
	}

	var inheritedTargets []string
	if followUpID != "" && !hasExplicitSelector {
		var parent model.TicketDetail
		if err := c.doJSON(http.MethodGet, "/v1/tickets/"+url.PathEscape(followUpID), nil, "", &parent); err != nil {
			return fmt.Errorf("fetch follow-up survey %s: %w", followUpID, err)
		}
		inheritedTargets = filterFollowUpTargets(parent.Targets, parent.ExcludedTargets)
		if len(inheritedTargets) == 0 {
			return fmt.Errorf("follow-up survey %s has no remaining non-excluded targets", followUpID)
		}
	}

	payload := map[string]any{
		"project":  hostProject,
		"kind":     *kind,
		"title":    *title,
		"body":     bodyText,
		"priority": *priority,
	}
	if strings.TrimSpace(*slug) != "" {
		payload["slug"] = strings.TrimSpace(*slug)
	}
	if *draft {
		payload["draft"] = true
	}
	if followUpID != "" {
		payload["follow_up_of"] = followUpID
	}
	if len(targets) > 0 {
		payload["targets"] = []string(targets)
	} else if len(inheritedTargets) > 0 {
		payload["targets"] = inheritedTargets
	}
	if len(targetTopics) > 0 {
		payload["target_topics"] = []string(targetTopics)
	}
	if *toAll {
		payload["target_all"] = true
	}
	if excludedTargets := splitCommaList(excluded); len(excludedTargets) > 0 {
		payload["excluded_targets"] = excludedTargets
	}
	if len(labels) > 0 {
		payload["labels"] = []string(labels)
	}
	if len(topics) > 0 {
		payload["topics"] = []string(topics)
	}

	var out map[string]any
	if err := c.doJSON(http.MethodPost, "/v1/tickets", payload, *idemKey, &out); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	var resolved []string
	if rawTargets, ok := out["targets"].([]any); ok {
		for _, v := range rawTargets {
			if s, ok := v.(string); ok {
				resolved = append(resolved, s)
			}
		}
	}
	if len(resolved) > 0 {
		_, _ = fmt.Fprintf(stdout, "%s (targets: %s)\n", out["display_id"], strings.Join(resolved, ", "))
	} else {
		_, _ = fmt.Fprintf(stdout, "%s (no matching targets)\n", out["display_id"])
		writeForwardPointers(stderr,
			"flapboard projects",
			fmt.Sprintf("flapboard survey --to <slug> --title %q", *title))
	}
	if id, _ := out["display_id"].(string); id != "" {
		_, _ = fmt.Fprintf(stderr, "next: flapboard watch --ticket %s --once --json\n", id)
	}
	return nil
}

func cmdSurveyPause(args []string, stdout, stderr io.Writer) error {
	return runSurveySingleIDPatch(
		"survey pause",
		"usage: flapboard survey pause <id> [--as <actor>] [--json]",
		args,
		nil,
		func() map[string]any { return map[string]any{"status": "paused"} },
		stdout,
		stderr,
	)
}

func cmdSurveyResume(args []string, stdout, stderr io.Writer) error {
	var reping *bool
	var repingTargets stringSlice
	return runSurveySingleIDPatch(
		"survey resume",
		"usage: flapboard survey resume <id> [--reping] [--reping-target <slug>...] [--as <actor>] [--json]",
		args,
		func(fs *flag.FlagSet) {
			reping = fs.Bool("reping", false, "re-wake all non-excluded targets whose watermark is earlier than now")
			fs.Var(&repingTargets, "reping-target", "specific target project slug to re-wake (repeatable or comma-separated)")
		},
		func() map[string]any {
			payload := map[string]any{"status": "in_progress"}
			if *reping {
				payload["reping"] = true
			}
			if targets := splitCommaList(repingTargets); len(targets) > 0 {
				payload["reping_targets"] = targets
			}
			return payload
		},
		stdout,
		stderr,
	)
}

func cmdSurveyPublish(args []string, stdout, stderr io.Writer) error {
	return runSurveySingleIDPatch(
		"survey publish",
		"usage: flapboard survey publish <id> [--as <actor>] [--json]",
		args,
		nil,
		func() map[string]any {
			return map[string]any{"draft": false, "status": "in_progress"}
		},
		stdout,
		stderr,
	)
}

func runSurveySingleIDPatch(
	name, usage string,
	args []string,
	registerFlags func(*flag.FlagSet),
	buildPayload func() map[string]any,
	stdout, stderr io.Writer,
) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	asJSON := fs.Bool("json", false, "output JSON")
	if registerFlags != nil {
		registerFlags(fs)
	}
	positionals, err := parseVariadicFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) == 0 {
		return errors.New(usage)
	}
	if len(positionals) > 1 {
		return fmt.Errorf("unexpected argument(s): %s\n%s", strings.Join(positionals[1:], " "), usage)
	}
	id := strings.TrimSpace(positionals[0])
	if id == "" {
		return errors.New(usage)
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	var out map[string]any
	if err := c.doJSON(http.MethodPatch, "/v1/tickets/"+url.PathEscape(id), buildPayload(), "", &out); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	_, _ = fmt.Fprintf(stdout, "%s -> %s\n", out["display_id"], out["status"])
	return nil
}

func cmdSurveySkip(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard survey skip <id> <slug>... [--as <actor>] [--json]"
	fs := flag.NewFlagSet("survey skip", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	asJSON := fs.Bool("json", false, "output JSON")
	positionals, err := parseVariadicFlags(fs, args)
	if err != nil {
		return err
	}
	if len(positionals) < 2 {
		return errors.New(usage)
	}
	id := strings.TrimSpace(positionals[0])
	slugs := splitCommaList(positionals[1:])
	if id == "" || len(slugs) == 0 {
		return errors.New(usage)
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	var out map[string]any
	if err := c.doJSON(http.MethodPatch, "/v1/tickets/"+url.PathEscape(id), map[string]any{"add_excluded_targets": slugs}, "", &out); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	_, _ = fmt.Fprintf(stdout, "%s: skipped %s\n", out["display_id"], strings.Join(slugs, ", "))
	return nil
}

func splitCommaList(items []string) []string {
	var out []string
	for _, item := range items {
		for _, part := range strings.Split(item, ",") {
			if s := strings.TrimSpace(part); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func normalizeTargetSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if cp := model.CanonicalProject(s); cp != "" {
		return cp
	}
	return s
}

func filterFollowUpTargets(targets, excluded []string) []string {
	exSet := make(map[string]bool, len(excluded))
	for _, ex := range excluded {
		if norm := normalizeTargetSlug(ex); norm != "" {
			exSet[norm] = true
		}
	}
	seen := make(map[string]bool, len(targets))
	var out []string
	for _, t := range targets {
		norm := normalizeTargetSlug(t)
		if norm == "" || exSet[norm] || seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	return out
}

func cmdCommentResolve(resolve bool, args []string, stdout, stderr io.Writer) error {
	verb := "reopen"
	if resolve {
		verb = "resolve"
	}
	var positionals []string
	var flagArgs []string
	for i := 0; i < len(args); i++ {
		if strings.HasPrefix(args[i], "-") {
			flagArgs = append(flagArgs, args[i:]...)
			break
		}
		positionals = append(positionals, args[i])
	}
	fs := flag.NewFlagSet("comment "+verb, flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	positionals = append(positionals, fs.Args()...)
	usage := fmt.Sprintf("usage: flapboard comment %s <ticket-id> <comment-id> [--as <actor>]", verb)
	if len(positionals) < 2 {
		return errors.New(usage)
	}
	if len(positionals) > 2 {
		return fmt.Errorf("unexpected argument(s): %s\n%s", strings.Join(positionals[2:], " "), usage)
	}
	ticketID, commentID := positionals[0], positionals[1]

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	var out model.Comment
	endpoint := "/v1/tickets/" + url.PathEscape(ticketID) + "/comments/" + url.PathEscape(commentID)
	if err := c.doJSON(http.MethodPatch, endpoint, map[string]bool{"resolved": resolve}, "", &out); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	if out.Resolved {
		_, _ = fmt.Fprintf(stdout, "comment %s on %s resolved\n", out.ID, out.TicketID)
	} else {
		_, _ = fmt.Fprintf(stdout, "comment %s on %s reopened\n", out.ID, out.TicketID)
	}
	return nil
}

func cmdShow(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: flapboard show <id> [<id>...]")
	}
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	showComments := fs.Bool("comments", true, "include comments")
	threadID := fs.String("thread", "", "show only the comment subtree rooted at <comment-id>")
	asJSON := fs.Bool("json", false, "output JSON")
	ids, err := parseVariadicFlags(fs, args)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return errors.New("ticket ID is required")
	}

	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	details := make([]model.TicketDetail, 0, len(ids))
	for _, id := range ids {
		var detail model.TicketDetail
		if err := c.doJSON(http.MethodGet, "/v1/tickets/"+url.PathEscape(id), nil, "", &detail); err != nil {
			return err
		}
		if strings.TrimSpace(*threadID) != "" {
			sub, ok := model.FilterCommentSubtree(detail.Comments, *threadID)
			if !ok {
				return fmt.Errorf("comment %q not found on %s", *threadID, detail.ID)
			}
			detail.Comments = sub
		}
		if !*showComments {
			detail.Comments = nil
		}
		details = append(details, detail)
	}
	if *asJSON {
		if len(details) == 1 {
			return writeIndentedJSON(stdout, details[0])
		}
		return writeIndentedJSON(stdout, details)
	}

	for i, detail := range details {
		if i > 0 {
			_, _ = fmt.Fprint(stdout, "\n========================================\n\n")
		}
		renderTicketDetail(stdout, detail, *showComments)
	}
	return nil
}

func renderTicketDetail(stdout io.Writer, detail model.TicketDetail, showComments bool) {

	_, _ = fmt.Fprintf(stdout, "%s [%s | %s | %s]\n", detail.DisplayID, strings.ToUpper(detail.Status), detail.Kind, detail.Priority)
	if banner := externalBanner(detail.ExternalRef); banner != "" {
		_, _ = fmt.Fprintln(stdout, banner)
	}
	if badge := provenanceBanner(detail.Ticket); badge != "" {
		_, _ = fmt.Fprintln(stdout, badge)
	}
	if line := prMetadataLine(detail.Ticket); line != "" {
		_, _ = fmt.Fprintln(stdout, line)
	}
	_, _ = fmt.Fprintf(stdout, "Title:    %s\n", detail.Title)
	if detail.Request != nil {
		_, _ = fmt.Fprintf(stdout, "Request:  %s\n", requestSummary(detail.Ticket))
	}
	_, _ = fmt.Fprintf(stdout, "Project:  %s\n", detail.Project)
	_, _ = fmt.Fprintf(stdout, "Reporter: %s\n", detail.Reporter)
	if detail.Revision != "" {
		_, _ = fmt.Fprintf(stdout, "Revision: %s\n", detail.Revision)
	}
	if detail.DuplicateOf != "" {
		_, _ = fmt.Fprintf(stdout, "Duplicate: %s\n", detail.DuplicateOf)
	}
	if len(detail.Watchers) > 0 {
		_, _ = fmt.Fprintf(stdout, "Watchers: %s\n", strings.Join(detail.Watchers, ", "))
	}
	if len(detail.Labels) > 0 {
		_, _ = fmt.Fprintf(stdout, "Labels:   %s\n", strings.Join(detail.Labels, ", "))
	}
	if len(detail.Topics) > 0 {
		_, _ = fmt.Fprintf(stdout, "Topics:   %s\n", strings.Join(detail.Topics, ", "))
	}
	if len(detail.DependsOnRefs) > 0 {
		parts := make([]string, 0, len(detail.DependsOnRefs))
		for _, ref := range detail.DependsOnRefs {
			parts = append(parts, fmt.Sprintf("%s [%s]", ref.DisplayID, ref.Status))
		}
		_, _ = fmt.Fprintf(stdout, "Depends:  %s\n", strings.Join(parts, ", "))
	} else if len(detail.DependsOn) > 0 {
		_, _ = fmt.Fprintf(stdout, "Depends:  %s\n", strings.Join(detail.DependsOn, ", "))
	}
	if len(detail.BlocksRefs) > 0 {
		parts := make([]string, 0, len(detail.BlocksRefs))
		for _, ref := range detail.BlocksRefs {
			parts = append(parts, fmt.Sprintf("%s [%s]", ref.DisplayID, ref.Status))
		}
		_, _ = fmt.Fprintf(stdout, "Blocks:   %s\n", strings.Join(parts, ", "))
	}
	if detail.SurveyStatus != nil {
		ss := detail.SurveyStatus
		_, _ = fmt.Fprintf(stdout, "Survey:   %d responded · %d acked · %d pending\n", len(ss.Responded), len(ss.Acked), len(ss.Pending))
		if len(ss.Responded) > 0 {
			_, _ = fmt.Fprintf(stdout, "  Responded: %s\n", strings.Join(ss.Responded, ", "))
		}
		if len(ss.Acked) > 0 {
			_, _ = fmt.Fprintf(stdout, "  Acked:     %s\n", strings.Join(ss.Acked, ", "))
		}
		if len(ss.Pending) > 0 {
			_, _ = fmt.Fprintf(stdout, "  Pending:   %s\n", strings.Join(ss.Pending, ", "))
		}
	}
	if detail.Body != "" {
		_, _ = fmt.Fprintf(stdout, "\n%s\n", detail.Body)
	}
	if showComments && len(detail.Comments) > 0 {
		_, _ = fmt.Fprintf(stdout, "\n--- Discussion (%d) ---\n", len(detail.Comments))
		external := detail.IsGitHub()
		var renderNodes func(nodes []*model.CommentNode)
		renderNodes = func(nodes []*model.CommentNode) {
			for _, n := range nodes {
				cm := n.Comment
				indent := strings.Repeat("  ", n.Depth)
				prefix := indent
				if n.Depth > 0 {
					prefix = strings.Repeat("  ", n.Depth-1) + "└─ "
				}
				badge := ""
				if cm.Resolved {
					if cm.ResolvedBy != "" {
						badge = fmt.Sprintf(" [RESOLVED by %s]", cm.ResolvedBy)
					} else {
						badge = " [RESOLVED]"
					}
				}
				if vis := commentVisibilityBadge(cm, external); vis != "" {
					badge = " " + vis + badge
				}
				if pBadge := commentProvenanceBadge(cm); pBadge != "" {
					badge = " " + pBadge + badge
				}
				if cm.SourceRef != "" {
					badge += " (ref: " + cm.SourceRef + ")"
				}
				if cm.Response != nil {
					badge += fmt.Sprintf(" [response: %s by %s]", cm.Response.Outcome, cm.Response.Respondent)
				}
				_, _ = fmt.Fprintf(stdout, "\n%s[%s] %s (%s)%s:\n", prefix, cm.ID, cm.Author, cm.CreatedAt.UTC().Format(time.RFC3339), badge)
				bodyIndent := indent + "  "
				if n.Depth == 0 {
					bodyIndent = ""
				}
				for _, line := range strings.Split(cm.Body, "\n") {
					_, _ = fmt.Fprintf(stdout, "%s%s\n", bodyIndent, line)
				}
				renderNodes(n.Children)
			}
		}
		renderNodes(model.BuildCommentTree(detail.Comments))
	}
}

// prMetadataLine renders PR-specific metadata (direction, short head SHA, CI status,
// external state) for GitHub pull-request tickets. It returns "" for other tickets.
func prMetadataLine(t model.Ticket) string {
	ref := t.ExternalRef
	if ref == nil || ref.Kind != "pr" {
		return ""
	}
	var parts []string
	if ref.Direction != "" {
		parts = append(parts, "direction: "+ref.Direction)
	}
	if ref.HeadSHA != "" {
		parts = append(parts, "head: "+shortSHA(ref.HeadSHA))
	}
	if ci := t.Context["ci_status"]; ci != "" {
		parts = append(parts, "ci_status: "+ci)
	}
	if ref.State != "" {
		parts = append(parts, "external_state: "+ref.State)
	}
	if len(parts) == 0 {
		return ""
	}
	return "PR:       " + strings.Join(parts, " · ")
}

// externalBanner returns the "[EXTERNAL: github owner/repo#N]" banner for externally-sourced tickets.
func externalBanner(ref *model.ExternalRef) string {
	if ref == nil || ref.Adapter == "" {
		return ""
	}
	b := fmt.Sprintf("[EXTERNAL: %s %s]", ref.Adapter, ref.Key)
	if ref.Kind != "" && ref.State != "" {
		b += " (" + ref.Kind + ", " + ref.State + ")"
	} else if ref.Kind != "" {
		b += " (" + ref.Kind + ")"
	} else if ref.State != "" {
		b += " (" + ref.State + ")"
	}
	if ref.URL != "" {
		b += " " + ref.URL
	}
	return b
}

// commentVisibilityBadge returns [INTERNAL] / [PUBLIC · STATE] for comments on external tickets.
func commentVisibilityBadge(c model.Comment, external bool) string {
	if !external {
		return ""
	}
	if c.EffectiveVisibility() != model.VisibilityPublic {
		return "[INTERNAL]"
	}
	if c.ExternalState != "" {
		return "[PUBLIC · " + strings.ToUpper(strings.ReplaceAll(c.ExternalState, "_", " ")) + "]"
	}
	return "[PUBLIC]"
}

func provenanceBanner(t model.Ticket) string {
	var parts []string
	if t.LifecycleState != "" {
		parts = append(parts, strings.ToUpper(t.LifecycleState))
	}
	if t.Trust != "" {
		parts = append(parts, "trust:"+t.Trust)
	}
	if t.Sensitivity != "" {
		parts = append(parts, "sensitivity:"+t.Sensitivity)
	}
	if t.Provenance != "" {
		parts = append(parts, "provenance:"+t.Provenance)
	}
	if t.SourceRef != "" {
		parts = append(parts, "source:"+t.SourceRef)
	}
	if len(parts) == 0 {
		return ""
	}
	return "Trust:    [" + strings.Join(parts, " · ") + "]"
}

func compactProvenanceBadge(t model.Ticket) string {
	var parts []string
	if t.LifecycleState != "" {
		parts = append(parts, strings.ToUpper(t.LifecycleState))
	}
	if t.Trust != "" {
		parts = append(parts, t.Trust)
	}
	if t.Sensitivity != "" {
		parts = append(parts, t.Sensitivity)
	}
	if t.Provenance != "" {
		parts = append(parts, t.Provenance)
	}
	if len(parts) == 0 {
		return ""
	}
	return "[" + strings.Join(parts, " · ") + "]"
}

func commentProvenanceBadge(c model.Comment) string {
	var parts []string
	if c.Trust != "" {
		parts = append(parts, c.Trust)
	}
	if c.Sensitivity != "" {
		parts = append(parts, c.Sensitivity)
	}
	if c.Provenance != "" {
		parts = append(parts, c.Provenance)
	}
	if len(parts) == 0 {
		return ""
	}
	return "[" + strings.Join(parts, " · ") + "]"
}

func cmdList(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	reporter := fs.String("reporter", "", "filter by reporter")
	boardType := fs.String("type", "", "filter by board type (managed|external)")
	updatedSince := fs.String("updated-since", "", "RFC3339 timestamp")
	limit := fs.Int("limit", 0, "max results")
	asJSON := fs.Bool("json", false, "output JSON")
	var projects, sidings, statuses, kinds, labels, topics stringSlice
	fs.Var(&projects, "project", "project filter (repeatable)")
	fs.Var(&sidings, "siding", "siding filter, alias for --project (repeatable; mutually exclusive with --project)")
	fs.Var(&statuses, "status", "status filter (repeatable)")
	fs.Var(&kinds, "kind", "kind filter (repeatable)")
	fs.Var(&labels, "label", "label filter (repeatable)")
	fs.Var(&topics, "topic", "topic filter (repeatable)")
	all := fs.Bool("all", false, "include tickets of all statuses (default behavior when --status is omitted)")
	requests := fs.Bool("requests", false, "list only human requests, in Needs You queue order (priority, then human_rank)")
	selfFiled := fs.Bool("self-filed", false, "with --requests, keep only requests the caller filed for itself")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *selfFiled && !*requests {
		return errors.New("--self-filed requires --requests")
	}
	if *all && len(statuses) > 0 {
		return errors.New("cannot combine --all with --status")
	}
	boardFilters, err := resolveProjectOrSiding(projects, sidings)
	if err != nil {
		return err
	}

	q := buildFilterQuery(boardFilters, statuses, kinds, labels, topics, *reporter, *boardType, *updatedSince, *limit)
	if *requests {
		q.Set("requests", "1")
	}
	if *selfFiled {
		q.Set("self_filed", "1")
	}
	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	var resp struct {
		Tickets []listTicketRow `json:"tickets"`
	}
	if err := c.doJSON(http.MethodGet, "/v1/tickets?"+q.Encode(), nil, "", &resp); err != nil {
		if *requests {
			return dedicatedRouteSkewError(err, "GET /v1/tickets?requests=1")
		}
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, resp.Tickets)
	}
	if *requests {
		if err := writeRequestRows(stdout, resp.Tickets); err != nil {
			return err
		}
		if len(resp.Tickets) == 0 {
			writeEmptyState(stderr, "no open human requests")
		}
		return nil
	}
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TICKET\tSTATUS\tKIND\tTITLE")
	for _, tk := range resp.Tickets {
		title := tk.Title
		if badge := compactProvenanceBadge(tk.Ticket); badge != "" {
			title += " " + badge
		}
		if tk.DuplicateOf != "" {
			title += " [duplicate of " + tk.DuplicateOf + "]"
		}
		if tk.Request != nil {
			title += " [request: " + requestSummary(tk.Ticket) + "]"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", tk.DisplayID, tk.Status, tk.Kind, title)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(resp.Tickets) == 0 {
		filtered := listHasFilters(boardFilters, statuses, kinds, labels, topics, *reporter, *boardType, *updatedSince)
		msg, steps := listEmptyState(boardFilters, statuses, filtered)
		writeEmptyState(stderr, msg, steps...)
	}
	return nil
}

func cmdSearch(args []string, stdout, stderr io.Writer) error {
	query, flagArgs, _ := extractLeadingPositional(args)
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	reporter := fs.String("reporter", "", "filter by reporter")
	boardType := fs.String("type", "", "filter by board type (managed|external)")
	updatedSince := fs.String("updated-since", "", "RFC3339 timestamp")
	limit := fs.Int("limit", 0, "max results")
	asJSON := fs.Bool("json", false, "output JSON")
	var projects, sidings, statuses, kinds, labels, topics stringSlice
	fs.Var(&projects, "project", "project filter (repeatable)")
	fs.Var(&sidings, "siding", "siding filter, alias for --project (repeatable; mutually exclusive with --project)")
	fs.Var(&statuses, "status", "status filter (repeatable)")
	fs.Var(&kinds, "kind", "kind filter (repeatable)")
	fs.Var(&labels, "label", "label filter (repeatable)")
	fs.Var(&topics, "topic", "topic filter (repeatable)")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	if query == "" && fs.NArg() > 0 {
		query = strings.Join(fs.Args(), " ")
	}
	boardFilters, err := resolveProjectOrSiding(projects, sidings)
	if err != nil {
		return err
	}

	q := buildFilterQuery(boardFilters, statuses, kinds, labels, topics, *reporter, *boardType, *updatedSince, *limit)
	q.Set("q", query)
	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	var resp struct {
		Results []model.SearchResult `json:"results"`
	}
	if err := c.doJSON(http.MethodGet, "/v1/search?"+q.Encode(), nil, "", &resp); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, resp.Results)
	}
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "TICKET\tSTATUS\tKIND\tTITLE\tSNIPPET")
	for _, r := range resp.Results {
		title := r.Title
		if r.DuplicateOf != "" {
			title += " [duplicate of " + r.DuplicateOf + "]"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.DisplayID, r.Status, r.Kind, title, strings.ReplaceAll(r.Snippet, "\n", " "))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(resp.Results) == 0 {
		filtered := listHasFilters(boardFilters, statuses, kinds, labels, topics, *reporter, *boardType, *updatedSince)
		msg, steps := searchEmptyState(query, filtered)
		writeEmptyState(stderr, msg, steps...)
	}
	return nil
}

func cmdUpdate(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	usage := "usage: flapboard update <id> [flags]"
	id, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity")
	status := fs.String("status", "", "new status")
	priority := fs.String("priority", "", "new priority / queue rate (low|normal|high|urgent)")
	severity := fs.String("severity", "", "new impact severity (papercut|minor|major|blocker)")
	title := fs.String("title", "", "new title")
	slug := fs.String("slug", "", "new short kebab-case slug (renames ticket display ID)")
	body := fs.String("body", "", "new body")
	bodyFile := fs.String("body-file", "", "read new body from file ('-' for stdin)")
	comment := fs.String("comment", "", "optional comment to post alongside this update")
	commentFile := fs.String("comment-file", "", "read optional comment from file ('-' for stdin)")
	duplicateOf := fs.String("duplicate-of", "", "merge this ticket as duplicate of target ticket ID")
	humanRank := fs.Int64("human-rank", 0, "set the Needs You rank integer (lower sorts first within a priority)")
	clearHumanRank := fs.Bool("clear-human-rank", false, "clear the Needs You rank (mutually exclusive with --human-rank)")
	asJSON := fs.Bool("json", false, "output JSON")
	var addLabels, rmLabels, addTopics, rmTopics, addWatchers, rmWatchers, addDeps, rmDeps stringSlice
	fs.Var(&addLabels, "add-label", "label to add (repeatable)")
	fs.Var(&rmLabels, "remove-label", "label to remove (repeatable)")
	fs.Var(&addTopics, "add-topic", "topic to add (repeatable)")
	fs.Var(&rmTopics, "remove-topic", "topic to remove (repeatable)")
	fs.Var(&addWatchers, "add-watcher", "watcher actor to add (repeatable)")
	fs.Var(&rmWatchers, "remove-watcher", "watcher actor to remove (repeatable)")
	fs.Var(&addDeps, "depends-on", "blocker ticket ID to add (repeatable)")
	fs.Var(&addDeps, "blocked-by", "alias for --depends-on (repeatable)")
	fs.Var(&rmDeps, "remove-depends-on", "blocker ticket ID to remove (repeatable)")
	applyUpdateWatchOn := registerUpdateWatchOn(fs)
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	id, err = resolveSinglePositional(id, fs, "ticket ID is required", usage)
	if err != nil {
		return err
	}
	if humanRankSet(fs) && *clearHumanRank {
		return errors.New("--human-rank cannot be combined with --clear-human-rank")
	}
	if (humanRankSet(fs) || *clearHumanRank) && strings.TrimSpace(*duplicateOf) != "" {
		return errors.New("--human-rank and --clear-human-rank cannot be combined with --duplicate-of")
	}
	if strings.TrimSpace(*duplicateOf) != "" {
		mergeArgs := []string{id, "--into", strings.TrimSpace(*duplicateOf)}
		if *baseURL != "" {
			mergeArgs = append(mergeArgs, "--url", *baseURL)
		}
		if *token != "" {
			mergeArgs = append(mergeArgs, "--token", *token)
		}
		if *actor != "" {
			mergeArgs = append(mergeArgs, "--as", *actor)
		}
		if *comment != "" || *commentFile != "" {
			reasonText, rerr := resolveBody(*comment, *commentFile, stdin)
			if rerr != nil {
				return rerr
			}
			mergeArgs = append(mergeArgs, "--reason", reasonText)
		}
		if *asJSON {
			mergeArgs = append(mergeArgs, "--json")
		}
		return cmdMerge(mergeArgs, stdout, stderr)
	}

	payload := map[string]any{}
	if *status != "" {
		payload["status"] = *status
	}
	if *priority != "" {
		payload["priority"] = *priority
	}
	if *severity != "" {
		payload["severity"] = *severity
	}
	if *title != "" {
		payload["title"] = *title
	}
	if *slug != "" {
		payload["slug"] = *slug
	}
	if *body != "" || *bodyFile != "" {
		b, err := resolveBody(*body, *bodyFile, stdin)
		if err != nil {
			return err
		}
		payload["body"] = b
	}
	if len(addLabels) > 0 {
		payload["add_labels"] = []string(addLabels)
	}
	if len(rmLabels) > 0 {
		payload["remove_labels"] = []string(rmLabels)
	}
	if len(addTopics) > 0 {
		payload["add_topics"] = []string(addTopics)
	}
	if len(rmTopics) > 0 {
		payload["remove_topics"] = []string(rmTopics)
	}
	if len(addWatchers) > 0 {
		payload["add_watchers"] = []string(addWatchers)
	}
	if len(rmWatchers) > 0 {
		payload["remove_watchers"] = []string(rmWatchers)
	}
	if len(addDeps) > 0 {
		payload["add_depends_on"] = []string(addDeps)
	}
	if len(rmDeps) > 0 {
		payload["remove_depends_on"] = []string(rmDeps)
	}
	if err := applyUpdateWatchOn(payload); err != nil {
		return err
	}
	if humanRankSet(fs) {
		payload["human_rank"] = *humanRank
	}
	if *clearHumanRank {
		payload["human_rank"] = nil
	}

	commentText, err := resolveBody(*comment, *commentFile, stdin)
	if err != nil {
		return err
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	var out map[string]any
	composite := len(payload) > 0 && strings.TrimSpace(commentText) != ""
	if composite {
		// One request, so the hub writes the comment and the update as one batch and
		// watchers wake once.
		changes := maps.Clone(payload)
		changes["comment"] = commentText
		err := c.doJSON(http.MethodPost, "/v1/tickets/"+url.PathEscape(id)+"/changes", changes, "", &out)
		var se *httpStatusError
		if errors.As(err, &se) && se.statusCode == http.StatusNotFound && se.code == "" {
			// The hub predates the route and wrote nothing: use the two-request path.
			_, _ = fmt.Fprintln(stderr, "note: the hub does not support composite updates; posting the comment and the update separately (watchers get two events)")
			composite = false
		} else if err != nil {
			return err
		}
	}
	if !composite {
		if strings.TrimSpace(commentText) != "" {
			var commentOut map[string]any
			if err := c.doJSON(http.MethodPost, "/v1/tickets/"+url.PathEscape(id)+"/comments", map[string]any{"body": commentText}, "", &commentOut); err != nil {
				return err
			}
		}
		if err := c.doJSON(http.MethodPatch, "/v1/tickets/"+url.PathEscape(id), payload, "", &out); err != nil {
			return err
		}
	}
	if !*asJSON && strings.TrimSpace(*slug) != "" {
		if returnedSlug, _ := out["slug"].(string); returnedSlug != "" {
			wantNorm := strings.Trim(strings.ToLower(strings.TrimSpace(*slug)), "-")
			if returnedSlug != wantNorm {
				_, _ = fmt.Fprintf(stderr, "note: explicit --slug %q was normalized to %q\n", *slug, returnedSlug)
			}
		}
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	_, _ = fmt.Fprintf(stdout, "%s -> %s\n", out["display_id"], out["status"])
	return nil
}

func cmdAdopt(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard adopt <slug> [flags]"
	slug, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("adopt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	displayName := fs.String("name", "", "project display name")
	description := fs.String("description", "", "project description")
	prefix := fs.String("prefix", "", "explicit ticket ID prefix (e.g. PC)")
	repo := fs.String("repo", "", "source repository URL or identifier")
	fromInbox := fs.String("from-inbox", "", "use the project slug to move explicitly addressed inbox tickets, or an FTS query to narrow them; GitHub sources must match --repo")
	asJSON := fs.Bool("json", false, "output JSON")
	var kinds, keywords, topics, metaPairs stringSlice
	fs.Var(&kinds, "kind", "allowed ticket kind (repeatable)")
	fs.Var(&keywords, "keyword", "searchable project keyword/topic (repeatable)")
	fs.Var(&topics, "topic", "subscribe project to cross-project topic (repeatable)")
	fs.Var(&metaPairs, "meta", "searchable key=value project metadata (repeatable)")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	slug, err = resolveSinglePositional(slug, fs, "project slug is required", usage)
	if err != nil {
		return err
	}

	metaMap, err := parseContextPairs(metaPairs)
	if err != nil {
		return err
	}
	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"slug":         slug,
		"display_name": *displayName,
		"description":  *description,
		"id_prefix":    *prefix,
		"kinds":        []string(kinds),
		"repo":         *repo,
		"keywords":     []string(keywords),
		"topics":       []string(topics),
		"metadata":     metaMap,
		"from_inbox":   *fromInbox,
	}
	var resp struct {
		Project model.Project `json:"project"`
		Moved   []struct {
			model.Ticket
			DisplayID string `json:"display_id"`
		} `json:"moved"`
	}
	if err := c.doJSON(http.MethodPost, "/v1/projects", payload, "", &resp); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, resp)
	}
	_, _ = fmt.Fprintf(stdout, "Adopted %s (prefix %s)\n", resp.Project.Slug, resp.Project.EffectivePrefix())
	for _, m := range resp.Moved {
		disp := m.DisplayID
		if disp == "" {
			disp = m.Ticket.DisplayID()
		}
		_, _ = fmt.Fprintf(stdout, "  moved %s\n", disp)
	}
	writeForwardPointers(stderr,
		"flapboard list --project "+resp.Project.Slug,
		"flapboard watch --for "+resp.Project.Slug+" --once --json")
	return nil
}

func cmdProjects(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "show" {
		return cmdProjectShow(args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "update" {
		return cmdProjectUpdate(args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("projects", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	query := fs.String("query", "", "search projects by slug, name, description, repo, keywords, or metadata")
	fs.StringVar(query, "q", "", "alias for --query")
	boardType := fs.String("type", "", "filter by board type (managed|external)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	q := strings.TrimSpace(*query)
	if q == "" && fs.NArg() > 0 {
		q = strings.TrimSpace(strings.Join(fs.Args(), " "))
	}

	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	endpoint := "/v1/projects"
	qp := url.Values{}
	if q != "" {
		qp.Set("q", q)
	}
	if bt := strings.TrimSpace(*boardType); bt != "" {
		qp.Set("type", bt)
	}
	if encoded := qp.Encode(); encoded != "" {
		endpoint += "?" + encoded
	}
	var resp struct {
		Projects []model.ProjectSummary `json:"projects"`
	}
	if err := c.doJSON(http.MethodGet, endpoint, nil, "", &resp); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, resp.Projects)
	}
	tw := tabwriter.NewWriter(stdout, 0, 2, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "PROJECT\tTYPE\tPREFIX\tOPEN\tTOTAL\tKEYWORDS\tDESCRIPTION")
	for _, p := range resp.Projects {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%s\t%s\n",
			p.Slug, p.EffectiveType(), p.EffectivePrefix(), p.OpenCount, p.TotalCount, strings.Join(p.Keywords, ","), p.Description)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(resp.Projects) == 0 {
		msg, steps := projectsEmptyState(q, *boardType)
		writeEmptyState(stderr, msg, steps...)
	}
	return nil
}

func cmdProjectShow(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard projects show <slug>"
	slug, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("projects show", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	slug, err = resolveSinglePositional(slug, fs, "project slug is required", usage)
	if err != nil {
		return err
	}
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return errors.New("project slug is required")
	}

	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	var resp struct {
		Projects []model.ProjectSummary `json:"projects"`
	}
	if err := c.doJSON(http.MethodGet, "/v1/projects", nil, "", &resp); err != nil {
		return err
	}
	var found *model.ProjectSummary
	for i := range resp.Projects {
		if strings.EqualFold(resp.Projects[i].Slug, slug) {
			found = &resp.Projects[i]
			break
		}
	}
	if found == nil {
		return fmt.Errorf("project %q not found", slug)
	}
	if *asJSON {
		return writeIndentedJSON(stdout, found)
	}

	_, _ = fmt.Fprintf(stdout, "%s (%s | prefix %s)\n", found.Slug, found.EffectiveType(), found.EffectivePrefix())
	if found.DisplayName != "" {
		_, _ = fmt.Fprintf(stdout, "Name:        %s\n", found.DisplayName)
	}
	if found.Description != "" {
		_, _ = fmt.Fprintf(stdout, "Description: %s\n", found.Description)
	}
	if found.Repo != "" {
		_, _ = fmt.Fprintf(stdout, "Repo:        %s\n", found.Repo)
	}
	_, _ = fmt.Fprintf(stdout, "Tickets:     %d open / %d total\n", found.OpenCount, found.TotalCount)
	if len(found.Kinds) > 0 {
		_, _ = fmt.Fprintf(stdout, "Kinds:       %s\n", strings.Join(found.Kinds, ", "))
	}
	if len(found.Keywords) > 0 {
		_, _ = fmt.Fprintf(stdout, "Keywords:    %s\n", strings.Join(found.Keywords, ", "))
	}
	if len(found.Topics) > 0 {
		_, _ = fmt.Fprintf(stdout, "Topics:      %s\n", strings.Join(found.Topics, ", "))
	}
	if len(found.Metadata) > 0 {
		keys := make([]string, 0, len(found.Metadata))
		for k := range found.Metadata {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		pairs := make([]string, 0, len(keys))
		for _, k := range keys {
			pairs = append(pairs, fmt.Sprintf("%s=%s", k, found.Metadata[k]))
		}
		_, _ = fmt.Fprintf(stdout, "Metadata:    %s\n", strings.Join(pairs, ", "))
	}
	if found.Sync != nil && found.Sync.GitHub != nil {
		gh := found.Sync.GitHub
		_, _ = fmt.Fprintf(stdout, "GitHub Sync: enabled=%v repo=%s issues=%v prs=%v releases=%v\n",
			gh.Enabled, gh.EffectiveRepo(found.Repo), gh.Issues, gh.PullRequests, gh.Releases)
	}
	if found.BuiltIn {
		_, _ = fmt.Fprintf(stdout, "Built-in:    true\n")
	}
	if !found.CreatedAt.IsZero() {
		_, _ = fmt.Fprintf(stdout, "Created:     %s\n", found.CreatedAt.UTC().Format(time.RFC3339))
	}
	if !found.UpdatedAt.IsZero() {
		_, _ = fmt.Fprintf(stdout, "Updated:     %s\n", found.UpdatedAt.UTC().Format(time.RFC3339))
	}
	return nil
}

func cmdProjectUpdate(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard projects update <slug> [flags]"
	slug, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("projects update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	boardType := fs.String("type", "", "update board type (managed|external)")
	displayName := fs.String("name", "", "updated display name")
	description := fs.String("description", "", "updated description")
	repo := fs.String("repo", "", "updated repository URL or identifier")
	asJSON := fs.Bool("json", false, "output JSON")
	var kinds, addKeywords, removeKeywords, addTopics, removeTopics, setMetaPairs, removeMeta stringSlice
	fs.Var(&kinds, "kind", "replace allowed ticket kinds (repeatable)")
	fs.Var(&addKeywords, "add-keyword", "add searchable keyword (repeatable)")
	fs.Var(&removeKeywords, "remove-keyword", "remove searchable keyword (repeatable)")
	fs.Var(&addTopics, "add-topic", "subscribe project to cross-project topic (repeatable)")
	fs.Var(&removeTopics, "remove-topic", "unsubscribe project from topic (repeatable)")
	fs.Var(&setMetaPairs, "meta", "set searchable key=value metadata (repeatable)")
	fs.Var(&removeMeta, "remove-meta", "remove metadata key (repeatable)")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	slug, err = resolveSinglePositional(slug, fs, "project slug is required", usage)
	if err != nil {
		return err
	}

	payload := map[string]any{}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "type":
			payload["type"] = *boardType
		case "name":
			payload["display_name"] = *displayName
		case "description":
			payload["description"] = *description
		case "repo":
			payload["repo"] = *repo
		case "kind":
			payload["kinds"] = []string(kinds)
		}
	})
	if len(addKeywords) > 0 {
		payload["add_keywords"] = []string(addKeywords)
	}
	if len(removeKeywords) > 0 {
		payload["remove_keywords"] = []string(removeKeywords)
	}
	if len(addTopics) > 0 {
		payload["add_topics"] = []string(addTopics)
	}
	if len(removeTopics) > 0 {
		payload["remove_topics"] = []string(removeTopics)
	}
	if len(setMetaPairs) > 0 {
		m, err := parseContextPairs(setMetaPairs)
		if err != nil {
			return err
		}
		payload["set_metadata"] = m
	}
	if len(removeMeta) > 0 {
		payload["remove_metadata"] = []string(removeMeta)
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	var updated model.Project
	if err := c.doJSON(http.MethodPatch, "/v1/projects/"+url.PathEscape(slug), payload, "", &updated); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, updated)
	}
	_, _ = fmt.Fprintf(stdout, "Updated %s\n", updated.Slug)
	return nil
}

func cmdMove(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard move <id> --to <project>"
	id, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("move", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	to := fs.String("to", "", "target project slug (required)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	id, err = resolveSinglePositional(id, fs, "ticket ID is required", usage)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*to) == "" {
		return errors.New("--to project is required")
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	var resp struct {
		FromID string `json:"from_id"`
		Ticket struct {
			model.Ticket
			DisplayID string `json:"display_id"`
		} `json:"ticket"`
	}
	if err := c.doJSON(http.MethodPost, "/v1/tickets/"+url.PathEscape(id)+"/move", map[string]string{"project": *to}, "", &resp); err != nil {
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, resp)
	}
	disp := resp.Ticket.DisplayID
	if disp == "" {
		disp = resp.Ticket.Ticket.DisplayID()
	}
	_, _ = fmt.Fprintf(stdout, "%s -> %s\n", resp.FromID, disp)
	writeForwardPointers(stderr, "flapboard show "+disp)
	return nil
}

func parseForProjects(flagVals []string) []string {
	var raw []string
	if len(flagVals) > 0 {
		raw = flagVals
	} else if env := strings.TrimSpace(os.Getenv("FLAPBOARD_FOR")); env != "" {
		raw = []string{env}
	}
	var out []string
	seen := make(map[string]bool)
	for _, v := range raw {
		for _, part := range strings.Split(v, ",") {
			p := strings.ToLower(strings.TrimSpace(part))
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func cmdAttention(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("attention", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	var forProjs stringSlice
	fs.Var(&forProjs, "for", "responsible project slug (repeatable, or FLAPBOARD_FOR)")
	includeResolved := fs.Bool("include-resolved", false, "include resolved/closed tickets")
	includeDeferred := fs.Bool("include-deferred", false, "include actively deferred attention items")
	human := fs.Bool("human", false, "show the cross-project Needs You request queue (GET /v1/attention?human=1); no --for needed")
	project := fs.String("project", "", "with --human, narrow the Needs You queue to one project")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *human {
		if len(forProjs) > 0 {
			return errors.New("--human cannot be combined with --for")
		}
		if *includeResolved {
			return errors.New("--human cannot be combined with --include-resolved")
		}
		if *includeDeferred {
			return errors.New("--human cannot be combined with --include-deferred")
		}
		return runAttentionHuman(*baseURL, *token, strings.TrimSpace(*project), *asJSON, stdout, stderr)
	}
	if strings.TrimSpace(*project) != "" {
		return errors.New("--project requires --human (use --for to name a responsible project)")
	}
	projs := parseForProjects(forProjs)
	if len(projs) == 0 {
		return errors.New("at least one --for <project> (or FLAPBOARD_FOR) is required")
	}
	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}
	q := url.Values{}
	for _, p := range projs {
		q.Add("for", p)
	}
	if *includeResolved {
		q.Set("include_resolved", "1")
	}
	if *includeDeferred {
		q.Set("include_deferred", "1")
	}
	var resp struct {
		Items         []model.AttentionItem `json:"items"`
		DeferredCount int                   `json:"deferred_count,omitempty"`
	}
	if err := c.doJSON(http.MethodGet, "/v1/attention?"+q.Encode(), nil, "", &resp); err != nil {
		var httpErr *httpStatusError
		if errors.As(err, &httpErr) && httpErr.statusCode == http.StatusNotFound && httpErr.code == "" {
			return attentionVersionSkewError(projs)
		}
		return err
	}
	if *asJSON {
		return writeIndentedJSON(stdout, resp)
	}
	if len(resp.Items) == 0 {
		_, _ = fmt.Fprintf(stdout, "no pending attention for %s\n", strings.Join(projs, ", "))
		if !*includeDeferred && resp.DeferredCount > 0 {
			_, _ = fmt.Fprintf(stdout, "(%d deferred item(s) hidden; run with --include-deferred to inspect)\n", resp.DeferredCount)
		}
		return nil
	}
	for _, it := range resp.Items {
		cid := ""
		if it.LatestCommentID != "" {
			cid = " (" + it.LatestCommentID + ")"
		}
		actor := ""
		if it.LatestActor != "" {
			actor = " by " + it.LatestActor
		}
		deferred := ""
		if it.Deferral != nil {
			deferred = " [deferred until " + it.Deferral.ExpiresAt.UTC().Format(time.RFC3339) + "]"
		}
		rev := ""
		if it.Revision != "" {
			rev = " revision=" + it.Revision
		}
		_, _ = fmt.Fprintf(stdout, "[%s] %-18s %s  [%s/%s]  %s%s%s%s%s\n",
			it.ForProject, it.Reason, it.DisplayID, it.Status, it.Priority, it.Title, cid, actor, deferred, rev)
	}
	if !*includeDeferred && resp.DeferredCount > 0 {
		_, _ = fmt.Fprintf(stdout, "(%d deferred item(s) hidden; run with --include-deferred to inspect)\n", resp.DeferredCount)
	}
	return nil
}

func attentionVersionSkewError(projs []string) error {
	listFlags := make([]string, 0, len(projs))
	watchFlags := make([]string, 0, len(projs))
	for _, p := range projs {
		listFlags = append(listFlags, "--project "+p)
		watchFlags = append(watchFlags,
			fmt.Sprintf("--project %s --watcher project:%s/agent --exclude-actor project:%s/agent", p, p, p),
		)
	}
	return fmt.Errorf(
		"GET /v1/attention returned 404 (client/server version skew): upgrade the flapboard hub server, or fall back to `flapboard list %s` / `flapboard watch %s`",
		strings.Join(listFlags, " "),
		strings.Join(watchFlags, " "),
	)
}

func cmdAck(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: flapboard ack <id> [<id>...] --as project:<slug>/agent")
	}
	fs := flag.NewFlagSet("ack", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (e.g. project:<slug>/agent)")
	asJSON := fs.Bool("json", false, "output JSON")
	revision := fs.String("revision", "", "acknowledge only what was read: the revision token from show")
	ids, err := parseVariadicFlags(fs, args)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return errors.New("ticket ID is required")
	}
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return errors.New("ticket ID is required")
		}
	}
	if *revision != "" && len(ids) != 1 {
		return errors.New("--revision takes exactly one ticket ID; acknowledge one ticket per revision")
	}
	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	results := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		var out map[string]any
		if *revision != "" {
			route := "/v1/tickets/" + url.PathEscape(id) + "/ack-revision"
			if err := c.doJSON(http.MethodPost, route, map[string]any{"revision": *revision}, "", &out); err != nil {
				return dedicatedRouteSkewError(err, "POST "+route)
			}
		} else if err := c.doJSON(http.MethodPost, "/v1/tickets/"+url.PathEscape(id)+"/ack", nil, "", &out); err != nil {
			return err
		}
		results = append(results, out)
		if !*asJSON {
			_, _ = fmt.Fprintf(stdout, "acknowledged %v\n", out["display_id"])
		}
	}
	if *asJSON {
		if len(results) == 1 {
			return writeIndentedJSON(stdout, results[0])
		}
		return writeIndentedJSON(stdout, results)
	}
	return nil
}

// cmdGraph reads the policy-filtered dependency graph of one ticket (TG-D11).
func cmdGraph(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard graph <id> [--direction both|upstream|downstream] [--limit 1..100] [--cursor <id>] [--json]"
	id, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("graph", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	direction := fs.String("direction", "both", "neighbors to expand: both|upstream|downstream")
	limit := fs.Int("limit", 100, "direct neighbors per page (1..100)")
	cursor := fs.String("cursor", "", "continue after this neighbor canonical ID (from a pagination hint)")
	asJSON := fs.Bool("json", false, "output the raw graph JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	id, err = resolveSinglePositional(id, fs, "ticket ID is required", usage)
	if err != nil {
		return err
	}
	if *direction != "both" && *direction != "upstream" && *direction != "downstream" {
		return errors.New("--direction must be both, upstream, or downstream")
	}
	if *limit < 1 || *limit > 100 {
		return errors.New("--limit must be between 1 and 100")
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	q := url.Values{}
	q.Set("direction", *direction)
	q.Set("limit", strconv.Itoa(*limit))
	if *cursor != "" {
		q.Set("cursor", *cursor)
	}
	route := "/v1/tickets/" + url.PathEscape(id) + "/graph"
	var raw json.RawMessage
	if err := c.doJSON(http.MethodGet, route+"?"+q.Encode(), nil, "", &raw); err != nil {
		return dedicatedRouteSkewError(err, "GET "+route)
	}
	if *asJSON {
		return writeIndentedJSON(stdout, raw)
	}
	var g model.TicketGraph
	if err := json.Unmarshal(raw, &g); err != nil {
		return fmt.Errorf("decode graph: %w", err)
	}
	return renderTicketGraph(stdout, g, *direction, *limit, *baseURL)
}

// graphNodeLabel renders a node as "display_id (status, fulfillment)" for text output.
func graphNodeLabel(nodes map[string]model.GraphNode, id string) string {
	n, ok := nodes[id]
	if !ok {
		return id
	}
	name := n.DisplayID
	if name == "" {
		name = n.ID
	}
	if n.DuplicateOf != "" {
		return fmt.Sprintf("%s (%s, duplicate of %s, %s)", name, n.Status, n.DuplicateOf, n.Fulfillment)
	}
	return fmt.Sprintf("%s (%s, %s)", name, n.Status, n.Fulfillment)
}

// renderTicketGraph writes the human-readable graph summary. Attribution labels are the same
// recorded / unknown / withheld states the JSON carries.
func renderTicketGraph(w io.Writer, g model.TicketGraph, direction string, limit int, hubURL string) error {
	nodes := map[string]model.GraphNode{}
	for _, n := range g.Nodes {
		nodes[n.ID] = n
	}
	var b strings.Builder
	fmt.Fprintf(&b, "graph: %s\n", g.RootID)
	fmt.Fprintf(&b, "Scope: %s\n", g.Scope)
	if g.Complete {
		b.WriteString("Complete: yes\n")
	} else {
		reasons := "none reported"
		if len(g.IncompleteReasons) > 0 {
			reasons = strings.Join(g.IncompleteReasons, ", ")
		}
		fmt.Fprintf(&b, "Complete: no (%s)\n", reasons)
	}
	if !g.UpstreamScanComplete {
		b.WriteString("Upstream scan: limited (traversal stopped early)\n")
	}
	b.WriteString("\nNodes:\n")
	for _, n := range g.Nodes {
		role := "neighbor"
		if n.IsRoot {
			role = "root"
		}
		fmt.Fprintf(&b, "  %s [%s] %s upstream=%d downstream=%d title=%q\n",
			graphNodeLabel(nodes, n.ID), role, n.Kind, n.UpstreamCount, n.DownstreamCount, n.Title)
	}
	b.WriteString("\nEdges (from prerequisite -> to dependent):\n")
	if len(g.Edges) == 0 {
		b.WriteString("  none\n")
	}
	for _, e := range g.Edges {
		fmt.Fprintf(&b, "  %s -> %s attribution=%s", e.From, e.To, e.Attribution.State)
		if e.Attribution.State == model.AttributionRecorded {
			fmt.Fprintf(&b, " (project=%s principal=%s actor=%s)", e.Attribution.Project, e.Attribution.Principal, e.Attribution.Actor)
		}
		b.WriteString("\n")
	}
	b.WriteString("\nDeclined prerequisites:\n")
	if len(g.DeclinedPrerequisites) == 0 {
		b.WriteString("  none\n")
	}
	for _, d := range g.DeclinedPrerequisites {
		fmt.Fprintf(&b, "  %s depth=%d\n", graphNodeLabel(nodes, d.ID), d.Depth)
	}
	b.WriteString("\nIssues:\n")
	if len(g.Issues) == 0 {
		b.WriteString("  none\n")
	}
	for _, is := range g.Issues {
		fmt.Fprintf(&b, "  %s %s -> %s\n", is.Kind, is.From, is.To)
	}
	if g.Pagination.HasMore {
		// Keep an explicit --url so the continuation queries the same hub. The bearer token is never printed.
		urlFlag := ""
		if hubURL != "" {
			urlFlag = " --url '" + strings.ReplaceAll(hubURL, "'", `'\''`) + "'"
		}
		fmt.Fprintf(&b, "\nMore neighbors: flapboard graph %s%s --direction %s --limit %d --cursor %s\n",
			g.RootID, urlFlag, direction, limit, g.Pagination.NextCursor)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// cmdSubscribe manages a project's lifecycle subscription to one ticket (TG-D12). forceRemove is
// set by the unsubscribe alias, which only removes.
func cmdSubscribe(args []string, forceRemove bool, stdout, stderr io.Writer) error {
	name := "subscribe"
	usage := "usage: flapboard subscribe <id> [--project <slug>] --on <t1,t2|all> [--list] [--remove] [--json]"
	if forceRemove {
		name = "unsubscribe"
		usage = "usage: flapboard unsubscribe <id> [--project <slug>] [--json]"
	}
	id, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	project := fs.String("project", "", "subscribing project (default FLAPBOARD_PROJECT, then your actor's project)")
	var on *string
	var list, remove *bool
	if !forceRemove {
		on = fs.String("on", "", "transitions to receive: comma-separated of started,paused,declined,fulfilled,reopened,closed or all")
		list = fs.Bool("list", false, "list lifecycle subscriptions on the ticket")
		remove = fs.Bool("remove", false, "remove the project's subscription")
	}
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	id, err = resolveSinglePositional(id, fs, "ticket ID is required", usage)
	if err != nil {
		return err
	}
	mode := "subscribe"
	var transitions []string
	if forceRemove {
		mode = "remove"
	} else {
		if *list && *remove {
			return errors.New("--list and --remove cannot be combined")
		}
		switch {
		case *list:
			mode = "list"
		case *remove:
			mode = "remove"
		default:
			for _, t := range strings.Split(*on, ",") {
				if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
					transitions = append(transitions, t)
				}
			}
			if len(transitions) == 0 {
				return errors.New("--on is required: comma-separated transitions (started,paused,declined,fulfilled,reopened,closed) or all")
			}
		}
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	proj := strings.ToLower(strings.TrimSpace(*project))
	if proj == "" {
		proj = strings.TrimSpace(os.Getenv("FLAPBOARD_PROJECT"))
	}
	if proj == "" {
		proj = model.CanonicalProject(c.actor)
	}
	route := "/v1/tickets/" + url.PathEscape(id) + "/subscriptions"
	var out map[string]any
	switch mode {
	case "list":
		if err := c.doJSON(http.MethodGet, route, nil, "", &out); err != nil {
			return dedicatedRouteSkewError(err, "GET "+route)
		}
	case "remove":
		path := route
		if proj != "" {
			path += "?project=" + url.QueryEscape(proj)
		}
		if err := c.doJSON(http.MethodDelete, path, nil, "", &out); err != nil {
			return dedicatedRouteSkewError(err, "DELETE "+route)
		}
	default:
		body := map[string]any{"project": proj, "transitions": transitions}
		if err := c.doJSON(http.MethodPut, route, body, "", &out); err != nil {
			return dedicatedRouteSkewError(err, "PUT "+route)
		}
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	return renderSubscriptionResult(stdout, mode, id, proj, out)
}

// renderSubscriptionResult writes the text form of a subscription response. The server resolves an
// omitted project from the request scope, so the confirmation names the project it returned, not the
// one the CLI selected locally.
func renderSubscriptionResult(w io.Writer, mode, id, proj string, out map[string]any) error {
	switch mode {
	case "remove":
		if p, _ := out["project"].(string); p != "" {
			proj = p
		}
	case "subscribe":
		if sub, ok := out["subscription"].(map[string]any); ok {
			if p, _ := sub["project"].(string); p != "" {
				proj = p
			}
		}
	}
	switch mode {
	case "list":
		subs, _ := out["subscriptions"].([]any)
		if len(subs) == 0 {
			_, err := fmt.Fprintf(w, "no lifecycle subscriptions on %s\n", id)
			return err
		}
		fmt.Fprintf(w, "lifecycle subscriptions on %s:\n", id)
		for _, raw := range subs {
			sub, _ := raw.(map[string]any)
			ts, _ := sub["transitions"].([]any)
			names := make([]string, 0, len(ts))
			for _, t := range ts {
				names = append(names, fmt.Sprint(t))
			}
			fmt.Fprintf(w, "  %v: %s\n", sub["project"], strings.Join(names, ","))
		}
		return nil
	case "remove":
		if removed, _ := out["removed"].(bool); !removed {
			_, err := fmt.Fprintf(w, "no subscription for %s on %s\n", proj, id)
			return err
		}
		_, err := fmt.Fprintf(w, "unsubscribed %s from %s\n", proj, id)
		return err
	}
	_, err := fmt.Fprintf(w, "subscribed %s to %s\n", proj, id)
	return err
}

func cmdUnwatch(args []string, stdout, stderr io.Writer) error {
	usage := "usage: flapboard unwatch <id> [--as project:<slug>/agent]"
	id, flagArgs, err := extractLeadingPositional(args)
	if err != nil {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("unwatch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	actor := fs.String("as", "", "actor identity (default FLAPBOARD_ACTOR)")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		return err
	}
	id, err = resolveSinglePositional(id, fs, "ticket ID is required", usage)
	if err != nil {
		return err
	}

	c, err := newClientWithStderr(*baseURL, *token, *actor, stderr)
	if err != nil {
		return err
	}
	var remove []string
	if strings.TrimSpace(c.actor) != "" {
		remove = append(remove, strings.TrimSpace(c.actor))
	}
	if proj := model.CanonicalProject(c.actor); proj != "" {
		remove = append(remove, "project:"+proj, "project:"+proj+"/agent", proj)
	}
	var out map[string]any
	if len(remove) > 0 {
		if err := c.doJSON(http.MethodPatch, "/v1/tickets/"+url.PathEscape(id), map[string]any{"remove_watchers": remove}, "", &out); err != nil {
			return err
		}
	}
	var ackOut map[string]any
	if err := c.doJSON(http.MethodPost, "/v1/tickets/"+url.PathEscape(id)+"/ack", map[string]any{}, "", &ackOut); err != nil {
		return err
	}
	if out == nil {
		out = ackOut
	}
	if *asJSON {
		return writeIndentedJSON(stdout, out)
	}
	_, _ = fmt.Fprintf(stdout, "unwatched %v\n", out["display_id"])
	return nil
}

// splitTicketFilters expands comma-separated --ticket values into one ticket per entry, trimming
// blanks, so `--ticket A-1,B-2` and `--ticket A-1 --ticket B-2` send the same repeated ticket query.
func splitTicketFilters(raw []string) []string {
	var out []string
	for _, v := range raw {
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func cmdWatch(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, watchUsageLine)
		fs.PrintDefaults()
		_, _ = fmt.Fprintln(stderr, watchOnceResumeNote)
		_, _ = fmt.Fprintln(stderr, watchDelegatedTriageNote)
	}
	baseURL := fs.String("url", "", "hub URL")
	token := fs.String("token", "", "bearer token")
	since := fs.String("since", "", "cursor '<epoch>:<seq>' or '<seq>'; when re-arming --once, pass the last event's '<epoch>:<seq>' here to avoid missing events between invocations")
	afterSeqRaw := fs.String("after-seq", "", "skip attention items and events at or below this cursor '<epoch>:<seq>' or '<seq>' (prevents parallel ack/update + re-arm bounce)")
	skipPending := fs.Bool("skip-pending", false, "with --for, skip attention.pending catch-up and wait for live events only")
	cursorFile := fs.String("cursor-file", "", "persist watch progress (epoch, seq, emitted seq-0 pending items) as JSON to this path; resumes from it unless --since/--after-seq are given")
	once := fs.Bool("once", false, "exit after first matching event or pending attention item")
	all := fs.Bool("all", false, "allow unscoped watch across all projects")
	includeSelf := fs.Bool("include-self", false, "with --for, also emit events authored by your own duty projects")
	asJSON := fs.Bool("json", false, "output NDJSON")
	actionable := fs.Bool("actionable", false, watchActionableUsage)
	compact := fs.Bool("compact", false, "one concise line per event, e.g. 'PROJ-12 · comment c1 by actor (seq 17)' (ignored with --json)")
	grace := fs.String("grace", "", "with --ticket and no --for, the re-arm grace window before a secondary watcher's un-acked attention bubbles up to the owning project's --for stream (default 15s; 0s disables the window)")
	addAllEvents := registerWatchAllEvents(fs)
	var forProjs, projects, watchers, topics, tickets, statuses, kinds, types, excludeActors stringSlice
	fs.Var(&forProjs, "for", "responsible project slug (repeatable, or FLAPBOARD_FOR): catches up on pending attention first, then watches project + cross-project threads without self-echo")
	fs.Var(&projects, "project", "project filter (repeatable)")
	fs.Var(&watchers, "watcher", "watcher actor filter (repeatable; ORed with --project when both are given)")
	fs.Var(&topics, "topic", "topic filter (repeatable)")
	fs.Var(&tickets, "ticket", "ticket ID filter (repeatable)")
	fs.Var(&statuses, "status", "status filter (repeatable)")
	fs.Var(&kinds, "kind", "kind filter (repeatable)")
	fs.Var(&types, "type", "event type filter (repeatable)")
	fs.Var(&excludeActors, "exclude-actor", "exclude events authored by actor (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	var afterEpoch string
	var afterSeq int64
	hasAfterSeq := false
	if raw := strings.TrimSpace(*afterSeqRaw); raw != "" {
		if i := strings.Index(raw, ":"); i >= 0 {
			afterEpoch, raw = raw[:i], raw[i+1:]
		}
		n, perr := strconv.ParseInt(raw, 10, 64)
		if perr != nil || n < 0 {
			return fmt.Errorf("invalid --after-seq %q: want '<epoch>:<seq>' or '<seq>'", *afterSeqRaw)
		}
		afterSeq = n
		hasAfterSeq = true
	}

	var cursor *watchCursor
	cursorResumed := false
	if p := strings.TrimSpace(*cursorFile); p != "" {
		var cerr error
		if cursor, cerr = loadWatchCursor(p, strings.TrimSpace(*since) == "" && !hasAfterSeq); cerr != nil {
			return cerr
		}
		if cursor.state.Epoch != "" || cursor.state.Seq > 0 {
			// The saved cursor drives after_seq exactly like an explicit --after-seq '<epoch>:<seq>'.
			afterEpoch, afterSeq, hasAfterSeq = cursor.state.Epoch, cursor.state.Seq, true
			cursorResumed = true
		}
	}

	// A ticket watch without an explicit --for is a secondary session (D-SW1): it is scoped to the
	// ticket only. FLAPBOARD_FOR and FLAPBOARD_ACTOR supply the owner used to suppress the owning
	// project's --for stream; they never add a for= filter to the secondary.
	secondary := len(tickets) > 0 && len(forProjs) == 0
	var owner string
	dutyProjs := parseForProjects(forProjs)
	if secondary {
		dutyProjs = nil
		if owners := parseForProjects(nil); len(owners) > 0 {
			owner = owners[0]
		} else {
			owner = model.CanonicalProject(os.Getenv("FLAPBOARD_ACTOR"))
		}
	}
	graceRaw := strings.TrimSpace(*grace)
	if graceRaw != "" {
		d, gerr := time.ParseDuration(graceRaw)
		if gerr != nil || d < 0 {
			return fmt.Errorf("invalid --grace %q: want a non-negative duration such as 15s", *grace)
		}
		if !secondary {
			return errors.New("--grace applies only to a secondary watch (--ticket without --for)")
		}
	}
	if !*all && len(dutyProjs) == 0 && len(projects) == 0 && len(watchers) == 0 && len(topics) == 0 && len(tickets) == 0 {
		inferred := model.CanonicalProject(os.Getenv("FLAPBOARD_ACTOR"))
		if inferred == "" {
			return errors.New("watch requires a scope: pass --for <project>, --project, --watcher, --topic, --ticket, or --all")
		}
		dutyProjs = []string{inferred}
	}

	c, err := newClientWithStderr(*baseURL, *token, "", stderr)
	if err != nil {
		return err
	}

	q := url.Values{}
	for _, v := range dutyProjs {
		q.Add("for", v)
	}
	if *includeSelf {
		q.Set("include_self", "1")
	}
	if len(dutyProjs) > 0 {
		// --all-events lifts the broad --for duty stream's defaults; a ticket-only or other non-duty
		// stream has none to lift, so the flag is a documented no-op there and sends no query.
		addAllEvents(q)
	}
	if secondary && owner != "" {
		q.Set("owner", owner)
		if graceRaw != "" {
			q.Set("grace", graceRaw)
		}
	}
	for _, v := range projects {
		q.Add("project", v)
	}
	for _, v := range watchers {
		q.Add("watcher", v)
	}
	for _, v := range topics {
		q.Add("topic", v)
	}
	for _, v := range splitTicketFilters(tickets) {
		q.Add("ticket", v)
	}
	for _, v := range statuses {
		q.Add("status", v)
	}
	for _, v := range kinds {
		q.Add("kind", v)
	}
	for _, v := range types {
		q.Add("type", v)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	effectiveSince := strings.TrimSpace(*since)
	if effectiveSince == "" && cursor != nil {
		effectiveSince = cursor.sinceCursor()
	}
	if effectiveSince == "" && (hasAfterSeq || afterSeq > 0) {
		if afterEpoch != "" {
			effectiveSince = fmt.Sprintf("%s:%d", afterEpoch, afterSeq)
		} else {
			effectiveSince = fmt.Sprintf("%d", afterSeq)
		}
	}
	return watchStream(ctx, watchConfig{
		client:         c,
		forProjects:    dutyProjs,
		query:          q,
		excludeActors:  excludeActors,
		since:          effectiveSince,
		afterSeq:       afterSeq,
		afterEpoch:     afterEpoch,
		hasAfterSeq:    hasAfterSeq,
		skipPending:    *skipPending,
		stderr:         stderr,
		once:           *once,
		asJSON:         *asJSON,
		actionable:     effectiveWatchActionable(*actionable, len(dutyProjs) > 0),
		compact:        *compact,
		initialBackoff: 250 * time.Millisecond,
		maxBackoff:     5 * time.Second,
		cursor:         cursor,
		cursorResumed:  cursorResumed,
	}, stdout)
}

type watchConfig struct {
	client         *apiClient
	forProjects    []string
	query          url.Values
	excludeActors  []string
	since          string
	afterSeq       int64
	afterEpoch     string // optional epoch half of an '<epoch>:<seq>' --after-seq cursor
	hasAfterSeq    bool
	skipPending    bool
	stderr         io.Writer
	once           bool
	asJSON         bool
	actionable     bool // with --actionable, skip events watchEventActionable rejects
	compact        bool // with --compact, one concise line per event (JSON wins when both are set)
	initialBackoff time.Duration
	maxBackoff     time.Duration
	// idleTimeout bounds silence on the stream (keepalives included); 0 uses watchIdleTimeout.
	idleTimeout time.Duration
	// cursor, when set by --cursor-file, persists progress and suppresses already-delivered seq-0 items.
	cursor *watchCursor
	// cursorResumed is set when the stored cursor (not an explicit --since/--after-seq) supplied the cutoff.
	cursorResumed bool
}

// watchCursorState is the JSON document written by watch --cursor-file.
type watchCursorState struct {
	Epoch       string           `json:"epoch"`
	Seq         int64            `json:"seq"`
	SeenZeroSeq []string         `json:"seen_zero_seq"`
	SeenPending map[string]int64 `json:"seen_pending,omitempty"`
}

// watchCursor is the on-disk watch progress. Seq-zero attention items are remembered as "<ticket_id>:<reason>".
type watchCursor struct {
	path  string
	state watchCursorState
}

// loadWatchCursor reads a cursor file when resume is set. A missing file is an empty cursor.
// Plain "<epoch>:<seq>" (or "<seq>") files are accepted as well as JSON.
func loadWatchCursor(path string, resume bool) (*watchCursor, error) {
	c := &watchCursor{path: path, state: watchCursorState{SeenZeroSeq: []string{}}}
	if !resume {
		return c, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read --cursor-file %s: %w", path, err)
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return c, nil
	}
	if strings.HasPrefix(text, "{") {
		if err := json.Unmarshal([]byte(text), &c.state); err != nil {
			return nil, fmt.Errorf("parse --cursor-file %s: %w", path, err)
		}
		if c.state.SeenZeroSeq == nil {
			c.state.SeenZeroSeq = []string{}
		}
		return c, nil
	}
	if i := strings.Index(text, ":"); i >= 0 {
		c.state.Epoch, text = text[:i], text[i+1:]
	}
	n, perr := strconv.ParseInt(text, 10, 64)
	if perr != nil || n < 0 {
		return nil, fmt.Errorf("invalid --cursor-file %s: want JSON or '<epoch>:<seq>'", path)
	}
	c.state.Seq = n
	return c, nil
}

// sinceCursor returns the stream cursor to resume from, or "" for a fresh cursor.
func (c *watchCursor) sinceCursor() string {
	switch {
	case c == nil:
		return ""
	case c.state.Epoch != "":
		return fmt.Sprintf("%s:%d", c.state.Epoch, c.state.Seq)
	case c.state.Seq > 0:
		return strconv.FormatInt(c.state.Seq, 10)
	}
	return ""
}

// observe folds a hub SSE position into the cursor. A known epoch that changes rotates the cursor:
// seq resets to 0 and remembered pending/seq-zero items are forgotten, so post-reindex items are re-delivered once.
func (c *watchCursor) observe(epoch string, seq int64) {
	if c == nil {
		return
	}
	if epoch != "" && epoch != c.state.Epoch {
		if c.state.Epoch != "" {
			c.state.Seq = 0
			c.state.SeenZeroSeq = []string{}
			c.state.SeenPending = nil
		}
		c.state.Epoch = epoch
	}
	if seq > c.state.Seq {
		c.state.Seq = seq
		for k, v := range c.state.SeenPending {
			if v <= c.state.Seq {
				delete(c.state.SeenPending, k)
			}
		}
	}
}

func watchItemKey(it model.AttentionItem) string {
	return it.TicketID + ":" + it.Reason
}

// suppresses reports whether an attention item was already delivered: seq>0 items at or below the
// SSE cursor or already emitted from a pending snapshot at this or a newer seq, and seq-0 items
// already recorded for this epoch. New seq-0 items are never suppressed.
func (c *watchCursor) suppresses(it model.AttentionItem) bool {
	if c == nil {
		return false
	}
	key := watchItemKey(it)
	if it.LatestSeq > 0 {
		if it.LatestSeq <= c.state.Seq {
			return true
		}
		return c.state.SeenPending[key] >= it.LatestSeq
	}
	return slices.Contains(c.state.SeenZeroSeq, key)
}

// recordAttention remembers an emitted pending attention item without advancing the SSE stream cursor
// past unprocessed events.
func (c *watchCursor) recordAttention(it model.AttentionItem, epoch string) {
	if c == nil {
		return
	}
	c.observe(epoch, 0)
	key := watchItemKey(it)
	if it.LatestSeq > 0 {
		if c.state.SeenPending == nil {
			c.state.SeenPending = map[string]int64{}
		}
		if it.LatestSeq > c.state.SeenPending[key] {
			c.state.SeenPending[key] = it.LatestSeq
		}
		return
	}
	if !slices.Contains(c.state.SeenZeroSeq, key) {
		c.state.SeenZeroSeq = append(c.state.SeenZeroSeq, key)
	}
}

// undelivered returns the items not yet delivered, judged against the cursor as it stood before this batch.
func (c *watchCursor) undelivered(items []model.AttentionItem) []model.AttentionItem {
	if c == nil {
		return items
	}
	out := make([]model.AttentionItem, 0, len(items))
	for _, it := range items {
		if !c.suppresses(it) {
			out = append(out, it)
		}
	}
	return out
}

// fetchUnfilteredAttention reads all pending attention items without after_seq, returning them with the
// response epoch. Daemons drop seq-0 items whenever after_seq is sent, so a cursor-file watch asks again.
func fetchUnfilteredAttention(ctx context.Context, cfg watchConfig, httpClient *http.Client, readTimeout time.Duration) ([]model.AttentionItem, string, error) {
	aq := url.Values{}
	for _, p := range cfg.forProjects {
		aq.Add("for", p)
	}
	attCtx, wd := newIdleWatchdog(ctx, readTimeout)
	defer wd.stop()
	req, err := http.NewRequestWithContext(attCtx, http.MethodGet, cfg.client.baseURL+"/v1/attention?"+aq.Encode(), nil)
	if err != nil {
		return nil, "", err
	}
	cfg.client.applyAuthHeaders(req)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	body, _ := io.ReadAll(wd.reader(resp.Body))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("attention catch-up failed (%d): %s%s", resp.StatusCode, strings.TrimSpace(string(body)), rejectedTokenNote(resp.StatusCode, cfg.client.tokenPath))
	}
	var parsed struct {
		Items []model.AttentionItem `json:"items"`
		Epoch string                `json:"epoch"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, "", err
	}
	return parsed.Items, parsed.Epoch, nil
}

// persist atomically writes the cursor; a failure is returned so the caller never reports progress it did not save.
func (c *watchCursor) persist() error {
	if c == nil || c.path == "" {
		return nil
	}
	if err := c.write(); err != nil {
		return fmt.Errorf("write --cursor-file %s: %w", c.path, err)
	}
	return nil
}

func (c *watchCursor) write() error {
	b, err := json.MarshalIndent(c.state, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(c.path), "."+filepath.Base(c.path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, werr := tmp.Write(b)
	if err := errors.Join(werr, tmp.Close()); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, c.path); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func watchStream(ctx context.Context, cfg watchConfig, stdout io.Writer) error {
	initialBackoff := cfg.initialBackoff
	if initialBackoff <= 0 {
		initialBackoff = 250 * time.Millisecond
	}
	maxBackoff := cfg.maxBackoff
	if maxBackoff <= 0 {
		maxBackoff = 5 * time.Second
	}
	backoff := initialBackoff
	lastCursor := strings.TrimSpace(cfg.since)
	printed := false
	var openBatch watchBatch
	httpClient := newWatchHTTPClient()
	readTimeout := cfg.idleTimeout
	if readTimeout <= 0 {
		readTimeout = watchIdleTimeout
	}
	var excluded map[string]struct{}
	if len(cfg.excludeActors) > 0 {
		excluded = make(map[string]struct{}, len(cfg.excludeActors))
		for _, a := range cfg.excludeActors {
			if a != "" {
				excluded[a] = struct{}{}
			}
		}
	}

	var cursorObserver func(epoch string, seq int64) error
	if cfg.cursor != nil {
		cursorObserver = func(epoch string, seq int64) error {
			// observe rotates the saved cursor when the live epoch differs, so live-only watches adopt the new epoch too.
			cfg.cursor.observe(epoch, seq)
			return cfg.cursor.persist()
		}
	}
	sleepBackoff := func() bool {
		timer := time.NewTimer(backoff)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
			return true
		}
	}

	for {
		if ctx.Err() != nil {
			if cfg.once && !printed {
				return ctx.Err()
			}
			return nil
		}

		// Forced attention catch-up on every initial connect AND reconnect (e.g. after hub restart),
		// unless --skip-pending is set.
		// A reconnect that finishes an open batch skips the attention catch-up.
		if len(cfg.forProjects) > 0 && !cfg.skipPending && openBatch.open == "" {
			aq := url.Values{}
			for _, p := range cfg.forProjects {
				aq.Add("for", p)
			}
			sentAfter := cfg.hasAfterSeq || cfg.afterSeq > 0
			if sentAfter {
				if cfg.afterEpoch != "" {
					aq.Set("after_seq", fmt.Sprintf("%s:%d", cfg.afterEpoch, cfg.afterSeq))
				} else {
					aq.Set("after_seq", fmt.Sprintf("%d", cfg.afterSeq))
				}
			}
			attCtx, attWD := newIdleWatchdog(ctx, readTimeout)
			attReq, err := http.NewRequestWithContext(attCtx, http.MethodGet, cfg.client.baseURL+"/v1/attention?"+aq.Encode(), nil)
			if err != nil {
				attWD.stop()
				return err
			}
			cfg.client.applyAuthHeaders(attReq)
			attResp, err := httpClient.Do(attReq)
			if err != nil {
				attWD.stop()
				if ctx.Err() != nil {
					if cfg.once && !printed {
						return ctx.Err()
					}
					return nil
				}
				if !sleepBackoff() {
					if cfg.once && !printed {
						return ctx.Err()
					}
					return nil
				}
				continue
			}
			attBody, _ := io.ReadAll(attWD.reader(attResp.Body))
			attWD.stop()
			_ = attResp.Body.Close()
			if attResp.StatusCode >= 400 && attResp.StatusCode < 500 {
				return fmt.Errorf("attention catch-up failed (%d): %s%s", attResp.StatusCode, strings.TrimSpace(string(attBody)), rejectedTokenNote(attResp.StatusCode, cfg.client.tokenPath))
			}
			if attResp.StatusCode != http.StatusOK {
				if !sleepBackoff() {
					if cfg.once && !printed {
						return ctx.Err()
					}
					return nil
				}
				continue
			}
			var parsed struct {
				Items []model.AttentionItem `json:"items"`
				Epoch string                `json:"epoch"`
			}
			if err = json.Unmarshal(attBody, &parsed); err == nil && cfg.afterEpoch != "" && parsed.Epoch != "" && parsed.Epoch != cfg.afterEpoch && cfg.stderr != nil {
				_, _ = fmt.Fprintf(cfg.stderr, "flapboard watch: epoch mismatch (cursor epoch %s, server epoch %s); cursor treated as reset\n", cfg.afterEpoch, parsed.Epoch)
			}
			batch := parsed.Items
			if err == nil && cfg.cursor != nil && cfg.cursorResumed {
				// Only a resumed cursor needs the unfiltered list; an explicit cutoff keeps the server's semantics.
				extra, extraEpoch, xerr := fetchUnfilteredAttention(ctx, cfg, httpClient, readTimeout)
				if xerr != nil || extraEpoch != parsed.Epoch {
					// A failed or epoch-divergent second read cannot be judged against one cursor; retry the cycle.
					if xerr == nil && cfg.stderr != nil {
						_, _ = fmt.Fprintf(cfg.stderr, "flapboard watch: hub epoch changed between attention reads; retrying\n")
					}
					if ctx.Err() != nil || !sleepBackoff() {
						if cfg.once && !printed {
							return ctx.Err()
						}
						return nil
					}
					continue
				}
				// Use the later unfiltered response as the authoritative pending snapshot so tickets
				// acknowledged or updated between reads are never re-emitted or duplicated.
				batch = extra
			}
			if cfg.cursor != nil && err == nil && parsed.Epoch != "" {
				if cfg.cursor.state.Epoch != "" && cfg.cursor.state.Epoch != parsed.Epoch && cfg.stderr != nil {
					_, _ = fmt.Fprintf(cfg.stderr, "flapboard watch: epoch rotated (cursor epoch %s, server epoch %s); cursor reset to seq 0\n", cfg.cursor.state.Epoch, parsed.Epoch)
				}
				cfg.cursor.observe(parsed.Epoch, 0)
				if perr := cfg.cursor.persist(); perr != nil {
					return perr
				}
			}
			if err == nil && len(batch) > 0 {
				// Judge the whole batch against the cursor as it stood, then emit in ascending seq order so
				// the persisted cursor only moves forward past items that were already written.
				batch = cfg.cursor.undelivered(batch)
				if cfg.cursor != nil {
					slices.SortStableFunc(batch, func(a, b model.AttentionItem) int { return cmp.Compare(a.LatestSeq, b.LatestSeq) })
				}
				emitted := false
				for _, it := range batch {
					emitted = true
					if cfg.asJSON {
						ev := map[string]any{
							"type":              "attention.pending",
							"epoch":             parsed.Epoch,
							"seq":               it.LatestSeq,
							"for_project":       it.ForProject,
							"reason":            it.Reason,
							"ticket_id":         it.TicketID,
							"display_id":        it.DisplayID,
							"project":           it.Project,
							"status":            it.Status,
							"kind":              it.Kind,
							"priority":          it.Priority,
							"severity":          it.Severity,
							"title":             it.Title,
							"latest_comment_id": it.LatestCommentID,
							"latest_actor":      it.LatestActor,
							"waiting_since":     it.WaitingSince,
						}
						if it.Provenance != "" {
							ev["provenance"] = it.Provenance
						}
						if it.Trust != "" {
							ev["trust"] = it.Trust
						}
						if it.Sensitivity != "" {
							ev["sensitivity"] = it.Sensitivity
						}
						if it.SourceRef != "" {
							ev["source_ref"] = it.SourceRef
						}
						if it.LifecycleState != "" {
							ev["lifecycle_state"] = it.LifecycleState
						}
						if it.Revision != "" {
							ev["revision"] = it.Revision
						}
						b, _ := json.Marshal(ev)
						if _, werr := fmt.Fprintln(stdout, string(b)); werr != nil {
							return werr
						}
					} else if cfg.compact {
						if _, werr := fmt.Fprintln(stdout, formatCompactAttention(it)); werr != nil {
							return werr
						}
					} else {
						rev := ""
						if it.Revision != "" {
							rev = " revision=" + it.Revision
						}
						if _, werr := fmt.Fprintf(stdout, "[attention:%s] %s %s (%s) — %s%s\n",
							it.ForProject, it.Reason, it.DisplayID, it.Status, it.Title, rev); werr != nil {
							return werr
						}
					}
					printed = true
					cfg.cursor.recordAttention(it, parsed.Epoch)
					if perr := cfg.cursor.persist(); perr != nil {
						return perr
					}
				}
				if cfg.once && emitted {
					return nil
				}
			}
		}

		reqQuery := make(url.Values, len(cfg.query)+1)
		for k, v := range cfg.query {
			reqQuery[k] = append([]string(nil), v...)
		}
		if lastCursor != "" {
			reqQuery.Set("since", lastCursor)
		}

		endpoint := cfg.client.baseURL + "/v1/events"
		if encoded := reqQuery.Encode(); encoded != "" {
			endpoint += "?" + encoded
		}
		streamCtx, wd := newIdleWatchdog(ctx, readTimeout)
		req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		cfg.client.applyAuthHeaders(req)
		req.Header.Set("Accept", "text/event-stream")
		if lastCursor != "" {
			req.Header.Set("Last-Event-ID", lastCursor)
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			wd.stop()
			if ctx.Err() != nil {
				if cfg.once && !printed {
					return ctx.Err()
				}
				return nil
			}
			if !sleepBackoff() {
				if cfg.once && !printed {
					return ctx.Err()
				}
				return nil
			}
			continue
		}

		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(wd.reader(resp.Body))
			wd.stop()
			_ = resp.Body.Close()
			if resp.StatusCode >= 400 && resp.StatusCode < 500 {
				return fmt.Errorf("watch failed (%d): %s%s", resp.StatusCode, strings.TrimSpace(string(b)), rejectedTokenNote(resp.StatusCode, cfg.client.tokenPath))
			}
			if !sleepBackoff() {
				if cfg.once && !printed {
					return ctx.Err()
				}
				return nil
			}
			continue
		}

		gotEvent, werr := consumeSSEStreamBatch(wd.reader(resp.Body), watchRender{asJSON: cfg.asJSON, actionable: cfg.actionable, compact: cfg.compact}, cfg.once, excluded, &lastCursor, &printed, stdout, cursorObserver, &openBatch)
		wd.stop()
		if werr != nil {
			return werr
		}
		if wd.fired.Load() && cfg.stderr != nil {
			_, _ = fmt.Fprintf(cfg.stderr, "flapboard watch: no data from hub for %s (stream presumed dead); reconnecting from cursor %q\n", readTimeout, lastCursor)
		}
		_ = resp.Body.Close()
		if cfg.once && printed && openBatch.open == "" {
			return nil
		}
		if gotEvent {
			backoff = initialBackoff
		}
		if ctx.Err() != nil {
			if cfg.once && !printed {
				return ctx.Err()
			}
			return nil
		}
		if !sleepBackoff() {
			if cfg.once && !printed {
				return ctx.Err()
			}
			return nil
		}
	}
}

// watchRender selects how consumeSSEStreamRender writes events.
type watchRender struct {
	asJSON     bool
	actionable bool
	compact    bool
}

// watchEventActionable reports whether a live event should wake a `watch --actionable` consumer.
// Passive bookkeeping is dropped: ticket.acked and open -> in_progress status changes. Everything else,
// including terminal and needs_info transitions, passes through.
func watchEventActionable(ev model.Event) bool {
	switch ev.Type {
	case "ticket.acked":
		return false
	case "ticket.status_changed":
		if len(ev.Targets) > 0 {
			// An explicit reping wakes its recipients; never drop a targeted wake.
			return true
		}
		from, _ := ev.Payload["from"].(string)
		to, _ := ev.Payload["to"].(string)
		if to == "" {
			to = ev.Status
		}
		if from == "open" && to == "in_progress" {
			return false
		}
	}
	return true
}

// branchOrDisplayID names a branch event's repository and branch in place of the empty ticket ID.
func branchOrDisplayID(ev model.Event) string {
	switch ev.Type {
	case index.BranchUpdatedEventType:
		repo, _ := ev.Payload["repository"].(string)
		branch, _ := ev.Payload["branch"].(string)
		return repo + " " + branch
	case index.TagCreatedEventType, index.ReleasePublishedEventType:
		repo, _ := ev.Payload["repository"].(string)
		tag, _ := ev.Payload["tag"].(string)
		return repo + " " + tag
	}
	return ev.DisplayID
}

// formatCompactEvent renders one event as a single line: "<display id> · <what> by <actor> (seq N)".
func formatCompactEvent(ev model.Event) string {
	id := ev.DisplayID
	if id == "" {
		id = ev.TicketID
	}
	what := ev.Type
	switch ev.Type {
	case "comment.created":
		if cid, _ := ev.Payload["comment_id"].(string); cid != "" {
			what = "comment " + cid
		} else {
			what = "comment"
		}
	case "ticket.status_changed":
		from, _ := ev.Payload["from"].(string)
		to, _ := ev.Payload["to"].(string)
		if to == "" {
			to = ev.Status
		}
		what = fmt.Sprintf("status %s -> %s", from, to)
	}
	if ev.Type == index.BranchUpdatedEventType {
		repo, _ := ev.Payload["repository"].(string)
		branch, _ := ev.Payload["branch"].(string)
		oldRev, _ := ev.Payload["old_revision"].(string)
		newRev, _ := ev.Payload["new_revision"].(string)
		id = fmt.Sprintf("%s %s", repo, branch)
		what = fmt.Sprintf("%s %s..%s", ev.Type, shortRev(oldRev), shortRev(newRev))
	}
	if ev.Type == index.TagCreatedEventType || ev.Type == index.ReleasePublishedEventType {
		id = branchOrDisplayID(ev)
		if ev.Type == index.TagCreatedEventType {
			rev, _ := ev.Payload["revision"].(string)
			what = fmt.Sprintf("%s %s", ev.Type, shortRev(rev))
		} else {
			what = ev.Type
			if pre, _ := ev.Payload["prerelease"].(bool); pre {
				what += " (prerelease)"
			}
		}
	}
	return fmt.Sprintf("%s · %s by %s (seq %d)", id, what, ev.Actor, ev.Seq)
}

// formatCompactAttention renders one pending attention item as a single line, with any multiline title collapsed.
func formatCompactAttention(it model.AttentionItem) string {
	return fmt.Sprintf("%s · attention %s (%s) for %s: %s", it.DisplayID, it.Reason, it.Status, it.ForProject, singleLineText(it.Title))
}

// singleLineText collapses all whitespace runs (including newlines) to single spaces so text fits one line.
func singleLineText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func consumeSSEStream(body io.Reader, asJSON, once bool, excludedActors map[string]struct{}, lastCursor *string, printed *bool, stdout io.Writer, onCursor func(epoch string, seq int64) error) (bool, error) {
	return consumeSSEStreamRender(body, watchRender{asJSON: asJSON}, once, excludedActors, lastCursor, printed, stdout, onCursor)
}

func consumeSSEStreamRender(body io.Reader, r watchRender, once bool, excludedActors map[string]struct{}, lastCursor *string, printed *bool, stdout io.Writer, onCursor func(epoch string, seq int64) error) (bool, error) {
	return consumeSSEStreamBatch(body, r, once, excludedActors, lastCursor, printed, stdout, onCursor, &watchBatch{})
}

// watchBatch tracks the batch a `watch --once` run holds open: the payload.batch.id
// of a printed event that carried batch_more, or "" when none is open. While a batch
// is open the run keeps reading, across reconnects, until a frame closes it.
type watchBatch struct {
	open string
}

// sseBatchFields reads the additive batch markers from an event frame.
type sseBatchFields struct {
	BatchMore bool `json:"batch_more"`
	Payload   struct {
		Batch struct {
			ID string `json:"id"`
		} `json:"batch"`
	} `json:"payload"`
}

func consumeSSEStreamBatch(body io.Reader, r watchRender, once bool, excludedActors map[string]struct{}, lastCursor *string, printed *bool, stdout io.Writer, onCursor func(epoch string, seq int64) error, batch *watchBatch) (bool, error) {
	asJSON := r.asJSON
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var eventID, eventName, dataLine string
	gotEvent := false
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, ":") {
			// A comment (keepalive, or the end of a replay) closes an open batch.
			if once && batch.open != "" {
				batch.open = ""
				return gotEvent, nil
			}
			continue
		}
		if strings.HasPrefix(line, "id:") {
			eventID = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLine = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			continue
		}
		if line == "" && dataLine != "" {
			gotEvent = true
			var marks sseBatchFields
			if eventName != "resync_required" {
				_ = json.Unmarshal([]byte(dataLine), &marks)
			}
			inOpenBatch := false
			if once && batch.open != "" && eventName != "resync_required" {
				if marks.Payload.Batch.ID != batch.open {
					// Not part of this wake: exit without printing it or moving the cursor
					// past it, so the next run receives it as its own wake.
					batch.open = ""
					return gotEvent, nil
				}
				inOpenBatch = true
				if !marks.BatchMore {
					batch.open = ""
				}
			}
			if eventName == "resync_required" {
				batch.open = ""
			}
			if eventID != "" {
				*lastCursor = eventID
			}
			if eventName == "resync_required" {
				// head_seq moves only the live reconnect position; the saved delivery cursor is never advanced by a resync.
				var resync struct {
					Epoch   string `json:"epoch"`
					HeadSeq int64  `json:"head_seq"`
				}
				if err := json.Unmarshal([]byte(dataLine), &resync); err == nil && resync.Epoch != "" {
					*lastCursor = fmt.Sprintf("%s:%d", resync.Epoch, resync.HeadSeq)
					// Adopt the hub epoch at seq 0 only: the resync head is a live reconnect position, not delivered progress.
					if onCursor != nil {
						if perr := onCursor(resync.Epoch, 0); perr != nil {
							return gotEvent, perr
						}
					}
				}
				var werr error
				if asJSON {
					_, werr = fmt.Fprintln(stdout, dataLine)
				} else {
					_, werr = fmt.Fprintf(stdout, "[resync_required] %s\n", dataLine)
				}
				if werr != nil {
					return gotEvent, werr
				}
			} else {
				var ev model.Event
				hasEvent := json.Unmarshal([]byte(dataLine), &ev) == nil
				if eventID == "" && hasEvent && (ev.Epoch != "" || ev.Seq > 0) {
					*lastCursor = ev.Cursor()
				}
				if hasEvent && len(excludedActors) > 0 {
					if _, skip := excludedActors[ev.Actor]; skip {
						eventID = ""
						eventName = ""
						dataLine = ""
						if inOpenBatch && batch.open == "" {
							return gotEvent, nil
						}
						continue
					}
				}
				if hasEvent && r.actionable && !watchEventActionable(ev) {
					// Judged passive: not written, not counted as printed (so --once keeps waiting), but its cursor is consumed.
					if ev.Seq > 0 && onCursor != nil {
						if perr := onCursor(ev.Epoch, ev.Seq); perr != nil {
							return gotEvent, perr
						}
					}
					eventID = ""
					eventName = ""
					dataLine = ""
					if inOpenBatch && batch.open == "" {
						return gotEvent, nil
					}
					continue
				}
				var werr error
				if asJSON {
					_, werr = fmt.Fprintln(stdout, dataLine)
				} else if hasEvent && r.compact {
					_, werr = fmt.Fprintln(stdout, formatCompactEvent(ev))
				} else if hasEvent {
					_, werr = fmt.Fprintf(stdout, "%s  %-22s  %s  (%s by %s)\n",
						ev.Cursor(), ev.Type, branchOrDisplayID(ev), ev.Status, ev.Actor)
				} else {
					_, werr = fmt.Fprintln(stdout, dataLine)
				}
				if werr != nil {
					return gotEvent, werr
				}
				// Persist only after the event was written, so a failed write is replayed by the next run.
				if hasEvent && ev.Seq > 0 && onCursor != nil {
					if perr := onCursor(ev.Epoch, ev.Seq); perr != nil {
						return gotEvent, perr
					}
				}
			}
			*printed = true
			if once && !inOpenBatch && eventName != "resync_required" && marks.BatchMore && marks.Payload.Batch.ID != "" {
				// The rest of this batch follows: keep reading so it joins this wake.
				batch.open = marks.Payload.Batch.ID
			}
			eventID = ""
			eventName = ""
			dataLine = ""
			if once && batch.open == "" {
				return gotEvent, nil
			}
		}
	}
	return gotEvent, nil
}

type apiClient struct {
	baseURL string
	token   string
	// tokenPath is the token file the bearer token was read from, empty when it came from a flag, env or config.yaml.
	tokenPath     string
	actor         string
	callerProject string
	http          *http.Client
}

func (c *apiClient) applyAuthHeaders(req *http.Request) {
	if c == nil {
		return
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.callerProject != "" {
		req.Header.Set("X-Caller-Project", c.callerProject)
	}
}

func extractLeadingCallerProjectFlag(args []string) (string, []string, bool, error) {
	if len(args) == 0 {
		return "", args, false, nil
	}
	switch {
	case args[0] == "--caller-project":
		if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
			return "", nil, false, errors.New("--caller-project requires a project slug")
		}
		return strings.TrimSpace(args[1]), args[2:], true, nil
	case strings.HasPrefix(args[0], "--caller-project="):
		v := strings.TrimSpace(strings.TrimPrefix(args[0], "--caller-project="))
		if v == "" {
			return "", nil, false, errors.New("--caller-project requires a project slug")
		}
		return v, args[1:], true, nil
	default:
		return "", args, false, nil
	}
}

// resolveClientCallerProject determines the X-Caller-Project header to send on direct host CLI
// requests when using a kind: proxy machine token (FLAPBOARD-36). In FLAPBOARD_AUTH=proxy mode
// (inside jails behind yolo-jail's http_proxy), the proxy owns X-Caller-Project so the CLI omits it.
func resolveClientCallerProject(flagVal, actor string, cfg *config.Config, proxyMode bool) string {
	if proxyMode {
		return ""
	}
	for _, candidate := range []string{flagVal, os.Getenv("FLAPBOARD_CALLER_PROJECT")} {
		if v := strings.ToLower(strings.TrimSpace(candidate)); v != "" {
			return v
		}
	}
	// Derive from an explicit project:<slug> or project:<slug>/... actor before config default_project.
	a := strings.ToLower(strings.TrimSpace(actor))
	if rest, ok := strings.CutPrefix(a, "project:"); ok {
		slug, _, _ := strings.Cut(rest, "/")
		if slug != "" && model.ValidateProjectSlug(slug) == nil {
			return slug
		}
	}
	if cfg != nil {
		if v := strings.ToLower(strings.TrimSpace(cfg.DefaultProject)); v != "" {
			return v
		}
	}
	return ""
}

// Client authentication invariants: docs/reference/client-auth-without-token-file.md
type clientAuthMode string

const (
	authModeToken clientAuthMode = "token"
	authModeProxy clientAuthMode = "proxy"
)

func parseClientAuthMode(raw string) (clientAuthMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "token":
		return authModeToken, nil
	case "proxy":
		return authModeProxy, nil
	default:
		return "", fmt.Errorf("invalid FLAPBOARD_AUTH %q (valid values: token, proxy)", strings.TrimSpace(raw))
	}
}

type clientAuthResolution struct {
	token   string
	source  string
	proxy   bool
	warning string
	// path is the token file the token was read from; empty when it came from a flag, env or config.yaml.
	path string
}

// localTokenFiles lists the local client token files doctor inspects: FLAPBOARD_TOKEN_FILE and the
// default sibling token file next to config.yaml. Paths are de-duplicated; token values are never returned.
func localTokenFiles(cfgPath string) []string {
	var candidates []string
	if tf := strings.TrimSpace(os.Getenv("FLAPBOARD_TOKEN_FILE")); tf != "" {
		candidates = append(candidates, tf)
	}
	defaultCfgPath := cfgPath
	if defaultCfgPath == "" {
		defaultCfgPath, _ = config.DefaultConfigPath()
	}
	if defaultCfgPath != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(defaultCfgPath), "token"))
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range candidates {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// readLocalToken returns the trimmed contents of a token file, or "" when it is missing or unreadable.
func readLocalToken(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// staleTokenFiles lists local token files (other than activePath, the file the hub-accepted token came
// from) that hold a non-empty token different from activeTok.
func staleTokenFiles(activeTok, activePath, cfgPath string) []string {
	var stale []string
	for _, p := range localTokenFiles(cfgPath) {
		if p == activePath {
			continue
		}
		if tok := readLocalToken(p); tok != "" && tok != activeTok {
			stale = append(stale, p)
		}
	}
	return stale
}

// unmatchedLocalTokenFiles lists local token files holding a non-empty token that matches none of the
// active hub tokens (server mode).
func unmatchedLocalTokenFiles(hubTokens []string, cfgPath string) []string {
	var stale []string
	for _, p := range localTokenFiles(cfgPath) {
		tok := readLocalToken(p)
		if tok == "" {
			continue
		}
		matched := false
		for _, h := range hubTokens {
			if subtle.ConstantTimeCompare([]byte(tok), []byte(h)) == 1 {
				matched = true
			}
		}
		if !matched {
			stale = append(stale, p)
		}
	}
	return stale
}

// rejectedTokenPath returns the token file a 401 was sent with, or "" for any other status or token source.
func rejectedTokenPath(status int, path string) string {
	if status != http.StatusUnauthorized {
		return ""
	}
	return path
}

// rejectedTokenNote names the rejected token file on a 401 so the operator knows which file to fix; never the token value.
func rejectedTokenNote(status int, path string) string {
	if p := rejectedTokenPath(status, path); p != "" {
		return " (rejected token file: " + p + ")"
	}
	return ""
}

func resolveClientAuth(flagToken, cfgPath string, cfg *config.Config, requireToken bool) (clientAuthResolution, error) {
	mode, err := parseClientAuthMode(os.Getenv("FLAPBOARD_AUTH"))
	if err != nil {
		return clientAuthResolution{}, err
	}
	if mode == authModeProxy {
		return clientAuthResolution{
			source: "proxy mode (FLAPBOARD_AUTH=proxy)",
			proxy:  true,
		}, nil
	}

	if tok := strings.TrimSpace(flagToken); tok != "" {
		return clientAuthResolution{token: tok, source: "from --token"}, nil
	}
	if tok := strings.TrimSpace(os.Getenv("FLAPBOARD_TOKEN")); tok != "" {
		return clientAuthResolution{token: tok, source: "from FLAPBOARD_TOKEN"}, nil
	}

	missingTokenFile := ""
	if tf := strings.TrimSpace(os.Getenv("FLAPBOARD_TOKEN_FILE")); tf != "" {
		b, err := os.ReadFile(tf)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return clientAuthResolution{}, fmt.Errorf("read FLAPBOARD_TOKEN_FILE %s: %w", tf, err)
			}
			missingTokenFile = tf
		} else if tok := strings.TrimSpace(string(b)); tok != "" {
			return clientAuthResolution{token: tok, source: "from FLAPBOARD_TOKEN_FILE", path: tf}, nil
		} else {
			missingTokenFile = tf
		}
	}

	defaultCfgPath := cfgPath
	if defaultCfgPath == "" {
		defaultCfgPath, _ = config.DefaultConfigPath()
	}
	if defaultCfgPath != "" {
		defaultTokenPath := filepath.Join(filepath.Dir(defaultCfgPath), "token")
		if b, err := os.ReadFile(defaultTokenPath); err == nil {
			if tok := strings.TrimSpace(string(b)); tok != "" {
				if missingTokenFile != "" {
					return clientAuthResolution{
						token:   tok,
						path:    defaultTokenPath,
						source:  "from token file (fallback)",
						warning: fmt.Sprintf("warning: FLAPBOARD_TOKEN_FILE %s is missing or empty; using %s", missingTokenFile, defaultTokenPath),
					}, nil
				}
				return clientAuthResolution{token: tok, source: "from token file", path: defaultTokenPath}, nil
			}
		}
	}

	if cfg != nil {
		if tokens, err := cfg.ResolveTokens(); err == nil {
			for _, tok := range tokens {
				if tok = strings.TrimSpace(tok); tok != "" {
					if missingTokenFile != "" {
						return clientAuthResolution{
							token:   tok,
							source:  "from config.yaml (fallback)",
							warning: fmt.Sprintf("warning: FLAPBOARD_TOKEN_FILE %s is missing or empty; using config.yaml tokens", missingTokenFile),
						}, nil
					}
					return clientAuthResolution{token: tok, source: "from config.yaml"}, nil
				}
			}
		}
	}

	if missingTokenFile != "" {
		return clientAuthResolution{}, fmt.Errorf("FLAPBOARD_TOKEN_FILE %s is missing or empty and no fallback token was found in ~/.config/flapboard/token or config.yaml (set FLAPBOARD_TOKEN_FILE, create ~/.config/flapboard/token, or set FLAPBOARD_AUTH=proxy)", missingTokenFile)
	}
	if requireToken {
		return clientAuthResolution{}, errors.New("no bearer token available (set FLAPBOARD_TOKEN_FILE, create ~/.config/flapboard/token, or set FLAPBOARD_AUTH=proxy)")
	}
	return clientAuthResolution{}, nil
}

func newClient(baseURL, token, actor string) (*apiClient, error) {
	return newClientWithStderr(baseURL, token, actor, os.Stderr)
}

func newClientWithStderr(baseURL, token, actor string, stderr io.Writer) (*apiClient, error) {
	var cfg *config.Config
	if cfgPath, err := config.DefaultConfigPath(); err == nil {
		if loaded, err := config.Load(cfgPath); err == nil {
			cfg = loaded
		}
	}

	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(os.Getenv("FLAPBOARD_URL"))
	}
	if baseURL == "" && cfg != nil {
		baseURL = strings.TrimSpace(cfg.ClientURL)
	}
	if baseURL == "" {
		baseURL = "http://" + config.DefaultBindAddr
	}
	baseURL = strings.TrimRight(baseURL, "/")

	authRes, err := resolveClientAuth(token, "", cfg, false)
	if err != nil {
		return nil, err
	}
	if authRes.warning != "" && stderr != nil {
		_, _ = fmt.Fprintln(stderr, authRes.warning)
	}

	if actor == "" {
		actor = strings.TrimSpace(os.Getenv("FLAPBOARD_ACTOR"))
	}
	return &apiClient{
		baseURL:       baseURL,
		token:         authRes.token,
		tokenPath:     authRes.path,
		actor:         actor,
		callerProject: resolveClientCallerProject("", actor, cfg, authRes.proxy),
		http:          &http.Client{Timeout: 30 * time.Second},
	}, nil
}

type httpStatusError struct {
	statusCode int
	code       string
	msg        string
	hint       string
	// tokenPath is the token file a 401 was sent with; empty when the token did not come from a file.
	tokenPath string
}

func (e *httpStatusError) Error() string {
	return e.msg
}

func (c *apiClient) doJSON(method, path string, body any, idemKey string, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.baseURL+path, r)
	if err != nil {
		return err
	}
	c.applyAuthHeaders(req)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.actor != "" {
		req.Header.Set("X-Actor", c.actor)
	}
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var errEnv struct {
			Code  string `json:"code"`
			Error string `json:"error"`
			Hint  string `json:"hint,omitempty"`
		}
		if json.Unmarshal(raw, &errEnv) == nil && errEnv.Error != "" {
			return &httpStatusError{
				statusCode: resp.StatusCode,
				code:       errEnv.Code,
				msg:        fmt.Sprintf("%s (%d): %s%s", errEnv.Code, resp.StatusCode, errEnv.Error, rejectedTokenNote(resp.StatusCode, c.tokenPath)),
				hint:       errEnv.Hint,
				tokenPath:  rejectedTokenPath(resp.StatusCode, c.tokenPath),
			}
		}
		return &httpStatusError{
			statusCode: resp.StatusCode,
			msg:        fmt.Sprintf("HTTP %d: %s%s", resp.StatusCode, strings.TrimSpace(string(raw)), rejectedTokenNote(resp.StatusCode, c.tokenPath)),
			tokenPath:  rejectedTokenPath(resp.StatusCode, c.tokenPath),
		}
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

type statReader interface {
	io.Reader
	Stat() (os.FileInfo, error)
}

func isTerminalReader(r io.Reader) bool {
	if r == nil {
		return true
	}
	if f, ok := r.(*os.File); ok && f == nil {
		return true
	}
	if sr, ok := r.(statReader); ok {
		fi, err := sr.Stat()
		return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
	}
	return false
}

func readStdinBody(stdin io.Reader) (string, error) {
	if stdin == nil {
		return "", nil
	}
	b, err := io.ReadAll(io.LimitReader(stdin, model.MaxBodyBytes+1))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func resolveBody(inline, filePath string, stdin io.Reader) (string, error) {
	if filePath == "" {
		return model.NormalizeEscapedNewlines(inline), nil
	}
	if filePath == "-" {
		return readStdinBody(stdin)
	}
	b, err := os.ReadFile(filePath)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func parseContextPairs(pairs []string) (map[string]string, error) {
	if len(pairs) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		k, v, ok := strings.Cut(p, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, fmt.Errorf("invalid --context %q (expected key=val)", p)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out, nil
}

// Siding filter alias invariants: docs/reference/cli-siding-filter-alias.md
// resolveProjectOrSiding enforces mutual exclusion between --project and --siding
// and returns whichever slice was provided for forwarding to buildFilterQuery.
func resolveProjectOrSiding(projects, sidings []string) ([]string, error) {
	if len(projects) > 0 && len(sidings) > 0 {
		return nil, errors.New("cannot pass both --project and --siding")
	}
	if len(sidings) > 0 {
		return sidings, nil
	}
	return projects, nil
}

func buildFilterQuery(projects, statuses, kinds, labels, topics []string, reporter, boardType, updatedSince string, limit int) url.Values {
	q := url.Values{}
	for _, v := range projects {
		q.Add("project", v)
	}
	for _, v := range statuses {
		for _, part := range strings.Split(v, ",") {
			if s := strings.TrimSpace(part); s != "" {
				q.Add("status", s)
			}
		}
	}
	for _, v := range kinds {
		q.Add("kind", v)
	}
	for _, v := range labels {
		q.Add("label", v)
	}
	for _, v := range topics {
		q.Add("topic", v)
	}
	if reporter != "" {
		q.Set("reporter", reporter)
	}
	if bt := strings.TrimSpace(boardType); bt != "" {
		q.Set("type", bt)
	}
	if updatedSince != "" {
		q.Set("updated_since", updatedSince)
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	return q
}

// extractLeadingPositional allows both `flapboard show TILLR-1 --json` and `flapboard show --json TILLR-1`.
func extractLeadingPositional(args []string) (string, []string, error) {
	if len(args) == 0 {
		return "", nil, errors.New("missing argument")
	}
	if !strings.HasPrefix(args[0], "-") {
		return args[0], args[1:], nil
	}
	return "", args, nil
}

// parseVariadicFlags parses flags from args even when interspersed with or
// following positional arguments, returning the positional arguments in order.
func parseVariadicFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var positionals []string
	remaining := args
	for len(remaining) > 0 {
		if err := fs.Parse(remaining); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			break
		}
		rest := fs.Args()
		consumed := len(remaining) - len(rest)
		if consumed > 0 && remaining[consumed-1] == "--" {
			positionals = append(positionals, rest...)
			break
		}
		positionals = append(positionals, rest[0])
		remaining = rest[1:]
	}
	return positionals, nil
}

// resolveSinglePositional resolves the single required positional argument
// after extractLeadingPositional and flag parsing, rejecting unexpected extras.
func resolveSinglePositional(leading string, fs *flag.FlagSet, missingMsg, usage string) (string, error) {
	if leading != "" {
		if fs.NArg() > 0 {
			return "", fmt.Errorf("unexpected argument(s): %s\n%s", strings.Join(fs.Args(), " "), usage)
		}
		return leading, nil
	}
	if fs.NArg() == 0 {
		return "", errors.New(missingMsg)
	}
	if fs.NArg() > 1 {
		return "", fmt.Errorf("unexpected argument(s): %s\n%s", strings.Join(fs.Args()[1:], " "), usage)
	}
	return fs.Arg(0), nil
}

func writeIndentedJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

const readOnlyDebounceDelay = 150 * time.Millisecond

func watchStoreReadOnly(ctx context.Context, storeDir string, h *hub.Hub, logger *slog.Logger) {
	done, err := startWatchStoreReadOnly(ctx, storeDir, h, logger, readOnlyDebounceDelay)
	if err != nil {
		if logger != nil {
			logger.Warn("read-only store watcher init failed", "err", err)
		}
		return
	}
	<-done
}

func startWatchStoreReadOnly(ctx context.Context, storeDir string, h *hub.Hub, logger *slog.Logger, debounceDelay time.Duration) (<-chan struct{}, error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	addWatchRecursive(watcher, storeDir, logger)

	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() { _ = watcher.Close() }()

		var debounce *time.Timer
		var debounceC <-chan time.Time

		for {
			select {
			case <-ctx.Done():
				if debounce != nil {
					debounce.Stop()
				}
				return
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				if logger != nil {
					logger.Warn("read-only store watcher error", "err", err)
				}
			case ev, ok := <-watcher.Events:
				if !ok {
					return
				}
				if ev.Has(fsnotify.Create) {
					if fi, err := os.Stat(ev.Name); err == nil && fi.IsDir() {
						if !strings.HasPrefix(filepath.Base(ev.Name), ".") {
							addWatchRecursive(watcher, ev.Name, logger)
						}
					}
				}
				if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Remove|fsnotify.Rename) == 0 {
					continue
				}
				if strings.HasPrefix(filepath.Base(ev.Name), ".") {
					continue
				}
				if debounce == nil {
					debounce = time.NewTimer(debounceDelay)
					debounceC = debounce.C
				} else {
					if !debounce.Stop() {
						select {
						case <-debounce.C:
						default:
						}
					}
					debounce.Reset(debounceDelay)
				}
			case <-debounceC:
				debounceC = nil
				debounce = nil
				count, err := h.NotifyExternalChange()
				if err != nil {
					if logger != nil {
						logger.Warn("read-only store sync failed", "err", err)
					}
					continue
				}
				if logger != nil {
					logger.Info("read-only store synced", "tickets", count)
				}
			}
		}
	}()
	return done, nil
}

func addWatchRecursive(watcher *fsnotify.Watcher, root string, logger *slog.Logger) {
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != root && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if err := watcher.Add(path); err != nil && logger != nil {
			logger.Warn("read-only store watch add failed", "dir", path, "err", err)
		}
		return nil
	})
}

// anyLoopbackBind reports whether any bind address is a loopback address, in
// which case browsers reach the hub as localhost or 127.0.0.1 interchangeably.
func anyLoopbackBind(addrs []string) bool {
	for _, a := range addrs {
		host, _, err := net.SplitHostPort(a)
		if err != nil {
			host = a
		}
		if host == "localhost" || host == "::1" || strings.HasPrefix(host, "127.") {
			return true
		}
	}
	return false
}
