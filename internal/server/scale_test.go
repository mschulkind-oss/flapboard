package server

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mschulkind-oss/flapboard/internal/config"
	"github.com/mschulkind-oss/flapboard/internal/hub"
	"github.com/mschulkind-oss/flapboard/internal/index"
	"github.com/mschulkind-oss/flapboard/internal/model"
	"github.com/mschulkind-oss/flapboard/internal/store"
)

// scaleEnv is the opt-in environment variable selecting a scale tier.
const scaleEnv = "FLAPBOARD_SCALE"

// parseScaleTier maps a raw FLAPBOARD_SCALE value to a ticket count.
// Empty (after trimming) means skip; unrecognized values are an error listing valid tiers.
func parseScaleTier(raw string) (tickets int, skip bool, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return 0, true, nil
	case "10k":
		return 10_000, false, nil
	case "100k":
		return 100_000, false, nil
	case "1m":
		return 1_000_000, false, nil
	}
	return 0, false, fmt.Errorf("invalid %s=%q: valid tiers are 10k, 100k, 1m", scaleEnv, raw)
}

func TestParseScaleTier(t *testing.T) {
	cases := []struct {
		raw     string
		want    int
		skip    bool
		wantErr bool
	}{
		{raw: "", skip: true},
		{raw: "   ", skip: true},
		{raw: "10k", want: 10_000},
		{raw: " 100K ", want: 100_000},
		{raw: "1M", want: 1_000_000},
		{raw: "5k", wantErr: true},
		{raw: "10000", wantErr: true},
	}
	for _, tc := range cases {
		got, skip, err := parseScaleTier(tc.raw)
		if (err != nil) != tc.wantErr {
			t.Fatalf("parseScaleTier(%q) err = %v, wantErr %v", tc.raw, err, tc.wantErr)
		}
		if tc.wantErr {
			for _, tier := range []string{"10k", "100k", "1m"} {
				if !strings.Contains(err.Error(), tier) {
					t.Fatalf("error %q does not list tier %q", err, tier)
				}
			}
			continue
		}
		if got != tc.want || skip != tc.skip {
			t.Fatalf("parseScaleTier(%q) = (%d, %v), want (%d, %v)", tc.raw, got, skip, tc.want, tc.skip)
		}
	}
}

func TestFormatScaleTableCPUColumns(t *testing.T) {
	rows := []scaleRow{
		{name: "with-cpu", best: 2 * time.Millisecond, median: 3 * time.Millisecond,
			cpuBest: 4 * time.Millisecond, cpuMedian: 5 * time.Millisecond, cpuOK: true,
			db: "-", render: "-", bytes: 7},
		{name: "no-cpu", best: time.Millisecond, median: time.Millisecond, db: "-", render: "-"},
	}
	lines := strings.Split(strings.TrimSpace(formatScaleTable("title", rows)), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want 4:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	want := [][]string{
		{"title"},
		{"probe", "best", "median", "cpu_best", "cpu_median", "db_ms", "render_ms", "bytes"},
		{"with-cpu", "2ms", "3ms", "4ms", "5ms", "-", "-", "7"},
		{"no-cpu", "1ms", "1ms", "-", "-", "-", "-", "0"},
	}
	for i, w := range want {
		if got := strings.Fields(lines[i]); strings.Join(got, "|") != strings.Join(w, "|") {
			t.Fatalf("line %d = %q, want fields %q", i, lines[i], w)
		}
	}
}

type scaleRow struct {
	name      string
	best      time.Duration
	median    time.Duration
	cpuBest   time.Duration
	cpuMedian time.Duration
	cpuOK     bool
	db        string
	render    string
	bytes     int
}

// cpuCell renders a CPU reading, or "-" when the platform cannot report one.
func cpuCell(d time.Duration, ok bool) string {
	if !ok {
		return "-"
	}
	return d.String()
}

var serverTimingRe = regexp.MustCompile(`(db|render);dur=([0-9.]+)`)

func scaleMeasure(name string, runs int, fn func() (string, int)) scaleRow {
	fn() // warm-up
	durs := make([]time.Duration, 0, runs)
	cpus := make([]time.Duration, 0, runs)
	row := scaleRow{name: name, db: "-", render: "-", cpuOK: true}
	for i := 0; i < runs; i++ {
		cpuStart, okStart := processCPUTime()
		start := time.Now()
		hdr, n := fn()
		durs = append(durs, time.Since(start))
		cpuEnd, okEnd := processCPUTime()
		if okStart && okEnd {
			cpus = append(cpus, cpuEnd-cpuStart)
		} else {
			row.cpuOK = false
		}
		row.bytes = n
		for _, m := range serverTimingRe.FindAllStringSubmatch(hdr, -1) {
			if m[1] == "db" {
				row.db = m[2]
			} else {
				row.render = m[2]
			}
		}
	}
	sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
	row.best, row.median = durs[0], durs[len(durs)/2]
	if row.cpuOK && len(cpus) == runs {
		sort.Slice(cpus, func(i, j int) bool { return cpus[i] < cpus[j] })
		row.cpuBest, row.cpuMedian = cpus[0], cpus[len(cpus)/2]
	} else {
		row.cpuOK = false
	}
	return row
}

func formatScaleTable(title string, rows []scaleRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s\n%-34s %12s %12s %12s %12s %9s %10s %10s\n", title, "probe", "best", "median", "cpu_best", "cpu_median", "db_ms", "render_ms", "bytes")
	for _, r := range rows {
		fmt.Fprintf(&b, "%-34s %12v %12v %12s %12s %9s %10s %10d\n", r.name, r.best, r.median,
			cpuCell(r.cpuBest, r.cpuOK), cpuCell(r.cpuMedian, r.cpuOK), r.db, r.render, r.bytes)
	}
	return b.String()
}

func logScaleTable(t *testing.T, title string, rows []scaleRow) {
	t.Helper()
	t.Log(formatScaleTable(title, rows))
}

// seedScaleIndex bulk-loads n synthetic tickets directly into the ephemeral SQLite index.
func seedScaleIndex(t *testing.T, idx *index.Index, dbPath string, n int, projects []string) (hot string) {
	t.Helper()
	base := time.Now().UTC().Add(-365 * 24 * time.Hour).Truncate(time.Second)
	for _, p := range projects {
		if err := idx.UpsertProject(model.Project{Slug: p, DisplayName: p, IDPrefix: model.ProjectPrefix(p), CreatedAt: base, UpdatedAt: base}); err != nil {
			t.Fatalf("UpsertProject: %v", err)
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout=30000; PRAGMA synchronous=OFF`); err != nil {
		t.Fatalf("pragma: %v", err)
	}

	active := []string{"open", "triaged", "in_progress", "needs_info"}
	terminal := []string{"resolved", "closed"}
	kinds := []string{"bug", "feature", "task", "question"}
	const batch = 5000
	seqs := make(map[string]int, len(projects))
	step := (365 * 24 * time.Hour) / time.Duration(n)
	for start := 0; start < n; start += batch {
		tx, err := db.Begin()
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		tk, _ := tx.Prepare(`INSERT INTO tickets (id, slug, project, kind, title, body, status, priority, labels_json, reporter, context_json, external_ref_json, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, '["scale"]', ?, '{}', '{}', ?, ?)`)
		fts, _ := tx.Prepare(`INSERT INTO tickets_fts (ticket_id, title, body, labels, comments_text) VALUES (?, ?, ?, 'scale', ?)`)
		cm, _ := tx.Prepare(`INSERT INTO comments (id, ticket_id, author, body, created_at) VALUES ('c1', ?, 'seeder', ?, ?)`)
		ev, _ := tx.Prepare(`INSERT INTO events (epoch, type, project, ticket_id, display_id, status, kind, actor, timestamp, payload_json) VALUES ('scale', 'ticket.created', ?, ?, ?, ?, ?, 'seeder', ?, '{}')`)
		dep, _ := tx.Prepare(`INSERT OR IGNORE INTO ticket_dependencies (ticket_id, depends_on_id) VALUES (?, ?)`)
		end := start + batch
		if end > n {
			end = n
		}
		for i := start; i < end; i++ {
			proj := projects[i%len(projects)]
			seqs[proj]++
			id := model.FormatTicketID(proj, seqs[proj])
			status := terminal[i%2]
			if i%20 == 0 {
				status = active[(i/20)%len(active)]
			}
			created := base.Add(time.Duration(i) * step).Format(time.RFC3339)
			title := fmt.Sprintf("Ticket %d widget %s", i, []string{"crash", "render", "sync", "widget"}[i%4])
			if i%200 == 0 {
				title += " latency"
			}
			body := fmt.Sprintf("Synthetic body for ticket %d in %s.", i, proj)
			reporter := "seeder"
			if i%7 == 0 {
				reporter = "project:" + projects[(i+1)%len(projects)] + "/agent"
			}
			if _, err := tk.Exec(id, model.Slugify(title), proj, kinds[i%len(kinds)], title, body, status, "normal", reporter, created, created); err != nil {
				t.Fatalf("insert ticket: %v", err)
			}
			commentText := ""
			if i%5 == 0 {
				commentText = "seeded comment"
				if _, err := cm.Exec(id, commentText, created); err != nil {
					t.Fatalf("insert comment: %v", err)
				}
			}
			if _, err := fts.Exec(id, title, body, commentText); err != nil {
				t.Fatalf("insert fts: %v", err)
			}
			if _, err := ev.Exec(proj, id, id, status, kinds[i%len(kinds)], created); err != nil {
				t.Fatalf("insert event: %v", err)
			}
			if i > 0 && i%10 == 0 {
				if _, err := dep.Exec(id, model.FormatTicketID(projects[(i-1)%len(projects)], seqs[projects[(i-1)%len(projects)]])); err != nil {
					t.Fatalf("insert dep: %v", err)
				}
			}
			if i == 1 {
				hot = id
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit: %v", err)
		}
	}
	return hot
}

func scaleGet(h http.Handler, path string) (string, int) {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		panic(fmt.Sprintf("GET %s status %d", path, rec.Code))
	}
	return rec.Header().Get("Server-Timing"), rec.Body.Len()
}

func newScaleHub(t *testing.T) (*hub.Hub, *index.Index, string, *store.MarkdownStore) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StoreDir:     filepath.Join(dir, "store"),
		DBPath:       filepath.Join(dir, "flapboard.db"),
		AllowedHosts: []string{"example.com"},
	}
	st, err := store.NewMarkdownStore(cfg.StoreDir)
	if err != nil {
		t.Fatalf("NewMarkdownStore: %v", err)
	}
	idx, err := index.Open(cfg.DBPath)
	if err != nil {
		t.Fatalf("index.Open: %v", err)
	}
	h, err := hub.New(cfg, st, idx)
	if err != nil {
		t.Fatalf("hub.New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h, idx, cfg.DBPath, st
}

// TestScaleSpotCheck is the opt-in scale harness: FLAPBOARD_SCALE=10k|100k|1m.
// It prints latency tables and never gates timing; see docs/reference/scale-spot-check-harness.md.
func TestScaleSpotCheck(t *testing.T) {
	n, skip, err := parseScaleTier(os.Getenv(scaleEnv))
	if err != nil {
		t.Fatal(err)
	}
	if skip {
		t.Skipf("set %s=10k|100k|1m to run the scale spot-check", scaleEnv)
	}

	t.Run("volume", func(t *testing.T) {
		h, idx, dbPath, _ := newScaleHub(t)
		projects := make([]string, 25)
		for i := range projects {
			projects[i] = fmt.Sprintf("proj%02d", i+1)
		}
		seedStart := time.Now()
		hot := seedScaleIndex(t, idx, dbPath, n, projects)
		seedDur := time.Since(seedStart)
		var size int64
		for _, suffix := range []string{"", "-wal"} {
			if fi, err := os.Stat(dbPath + suffix); err == nil {
				size += fi.Size()
			}
		}
		srv, err := New(h, Options{HeartbeatInterval: 5 * time.Second})
		if err != nil {
			t.Fatalf("server.New: %v", err)
		}
		handler := srv.Handler()
		runs := 5
		httpProbe := func(name, path string) scaleRow {
			return scaleMeasure(name, runs, func() (string, int) { return scaleGet(handler, path) })
		}
		idxProbe := func(name string, fn func() error) scaleRow {
			return scaleMeasure(name, runs, func() (string, int) {
				if err := fn(); err != nil {
					t.Errorf("%s: %v", name, err)
				}
				return "", 0
			})
		}
		rows := []scaleRow{
			httpProbe("GET /v1/ui/board", "/v1/ui/board"),
			httpProbe("GET /v1/ui/board?project=proj01", "/v1/ui/board?project=proj01"),
			httpProbe("GET /v1/ui/board?q=latency", "/v1/ui/board?q=latency"),
			httpProbe("GET /v1/ui/tickets/<ID>", "/v1/ui/tickets/"+hot),
			httpProbe("GET /v1/ui/surveys", "/v1/ui/surveys"),
			idxProbe("Index.ListAttention", func() error { _, err := idx.ListAttention([]string{"proj01"}, false); return err }),
			idxProbe("Index.FlowStats 6h", func() error { _, err := idx.FlowStats("", "6h"); return err }),
			idxProbe("Index.FlowStats 24h", func() error { _, err := idx.FlowStats("", "24h"); return err }),
			idxProbe("Index.FlowStats 7d", func() error { _, err := idx.FlowStats("", "7d"); return err }),
			idxProbe("Index.ListProjectSummaries", func() error { _, err := idx.ListProjectSummaries(); return err }),
			idxProbe("Index.OutgoingCounts", func() error { _, err := idx.OutgoingCounts(); return err }),
			idxProbe("Index.DependencySummaries", func() error { _, _, err := idx.DependencySummaries(hot); return err }),
			idxProbe("Index.DependentTickets", func() error { _, err := idx.DependentTickets(hot); return err }),
			idxProbe("Index.SearchTickets", func() error {
				_, err := idx.SearchTickets("latency", index.ListFilter{Limit: 50})
				return err
			}),
		}
		t.Logf("tier=%d tickets seed=%v db=%.1f MiB", n, seedDur.Round(time.Millisecond), float64(size)/(1<<20))
		logScaleTable(t, fmt.Sprintf("volume tier %d tickets", n), rows)
		for _, r := range rows {
			if n >= 100_000 && r.median > 250*time.Millisecond {
				t.Logf("CLIFF? %s median %v exceeds 250ms ceiling", r.name, r.median)
			}
		}
	})

	t.Run("deep_comments", func(t *testing.T) {
		h, _, _, _ := newScaleHub(t)
		if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: "deep", DisplayName: "Deep", Actor: "scale"}); err != nil {
			t.Fatalf("AdoptProject: %v", err)
		}
		tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: "deep", Title: "Hot thread", Kind: "discussion", Actor: "scale"})
		if err != nil {
			t.Fatalf("CreateTicket: %v", err)
		}
		const comments = 1200
		var ids []string
		for i := 0; i < comments; i++ {
			parent := ""
			switch {
			case i%3 == 1 && len(ids) > 0:
				parent = ids[len(ids)-1] // chain
			case i%3 == 2 && len(ids) > 2:
				parent = ids[i/3] // sibling fan-out
			}
			_, c, _, err := h.AddComment(tk.ID, hub.AddCommentInput{Body: fmt.Sprintf("comment %d", i), ParentID: parent, Actor: "scale", NoWatch: true})
			if err != nil {
				t.Fatalf("AddComment %d: %v", i, err)
			}
			ids = append(ids, c.ID)
		}
		srv, err := New(h, Options{HeartbeatInterval: 5 * time.Second})
		if err != nil {
			t.Fatalf("server.New: %v", err)
		}
		handler := srv.Handler()
		var cs []model.Comment
		rows := []scaleRow{
			scaleMeasure("Index.GetTicket", 5, func() (string, int) {
				_, cs, err = h.GetTicket(tk.ID, "")
				if err != nil {
					t.Errorf("GetTicket: %v", err)
				}
				return "", len(cs)
			}),
			scaleMeasure("model.BuildCommentTree", 5, func() (string, int) { return "", len(model.BuildCommentTree(cs)) }),
			scaleMeasure("GET /v1/ui/tickets/<ID>", 5, func() (string, int) { return scaleGet(handler, "/v1/ui/tickets/"+tk.ID) }),
		}
		if len(cs) != comments {
			t.Fatalf("got %d comments, want %d", len(cs), comments)
		}
		logScaleTable(t, "deep comment thread (1200 comments)", rows)
	})

	t.Run("project_survey_fanout", func(t *testing.T) {
		h, _, _, _ := newScaleHub(t)
		slugs := make([]string, 100)
		for i := range slugs {
			slugs[i] = fmt.Sprintf("fan%03d", i+1)
			if _, _, err := h.AdoptProject(hub.AdoptProjectInput{Slug: slugs[i], DisplayName: slugs[i], Actor: "scale"}); err != nil {
				t.Fatalf("AdoptProject: %v", err)
			}
		}
		var surveys []model.Ticket
		for i := 0; i < 5; i++ {
			tk, _, err := h.CreateTicket(hub.CreateTicketInput{Project: slugs[i], Title: fmt.Sprintf("Survey %d", i), Kind: "question", Targets: slugs[50:], Actor: "scale"})
			if err != nil {
				t.Fatalf("CreateTicket survey: %v", err)
			}
			if len(tk.Targets) < 50 {
				t.Fatalf("survey has %d targets, want 50", len(tk.Targets))
			}
			surveys = append(surveys, tk)
		}
		srv, err := New(h, Options{HeartbeatInterval: 5 * time.Second})
		if err != nil {
			t.Fatalf("server.New: %v", err)
		}
		handler := srv.Handler()
		rows := []scaleRow{
			scaleMeasure("Index.ListProjectSummaries", 5, func() (string, int) {
				ps, err := h.ListProjectSummaries()
				if err != nil {
					t.Errorf("ListProjectSummaries: %v", err)
				}
				return "", len(ps)
			}),
			scaleMeasure("GET /v1/ui/surveys", 5, func() (string, int) { return scaleGet(handler, "/v1/ui/surveys") }),
			scaleMeasure("model.ComputeSurveyStatus x5", 5, func() (string, int) {
				for _, s := range surveys {
					model.ComputeSurveyStatus(s, nil)
				}
				return "", len(surveys)
			}),
		}
		logScaleTable(t, "100 projects / 5 x 50-target surveys", rows)
	})

	t.Run("event_filter_fanout", func(t *testing.T) {
		const events, filters = 10_000, 100
		evs := make([]model.Event, events)
		base := time.Now().UTC()
		for i := range evs {
			evs[i] = model.Event{
				Seq: int64(i + 1), Type: "ticket.created", Project: fmt.Sprintf("proj%02d", i%25),
				TicketID: fmt.Sprintf("P-%d", i), Actor: "scale", Watchers: []string{fmt.Sprintf("w%d", i%10)},
				Topics: []string{fmt.Sprintf("t%d", i%7)}, Targets: []string{fmt.Sprintf("proj%02d", (i+3)%25)},
				Timestamp: base,
			}
		}
		fs := make([]index.EventFilter, filters)
		for i := range fs {
			switch i % 4 {
			case 0:
				fs[i] = index.EventFilter{Projects: []string{fmt.Sprintf("proj%02d", i%25)}}
			case 1:
				fs[i] = index.EventFilter{Watchers: []string{fmt.Sprintf("w%d", i%10)}}
			case 2:
				fs[i] = index.EventFilter{Topics: []string{fmt.Sprintf("t%d", i%7)}}
			default:
				fs[i] = index.EventFilter{ForProjects: []string{fmt.Sprintf("proj%02d", i%25)}}
			}
		}
		matched := make([]int, filters)
		row := scaleMeasure("EventFilter.Matches 100x10k", 3, func() (string, int) {
			var wg sync.WaitGroup
			for i := range fs {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					c := 0
					for _, ev := range evs {
						if fs[i].Matches(ev) {
							c++
						}
					}
					matched[i] = c
				}(i)
			}
			wg.Wait()
			return "", 0
		})
		logScaleTable(t, "SSE EventFilter fan-out", []scaleRow{row})
		if matched[0] != events/25 {
			t.Fatalf("project filter matched %d events, want %d", matched[0], events/25)
		}
	})

	t.Run("markdown_reindex", func(t *testing.T) {
		_, idx, _, st := newScaleHub(t)
		const files = 2000
		dir := st.Root()
		base := time.Now().UTC().Truncate(time.Second)
		for p := 0; p < 10; p++ {
			slug := fmt.Sprintf("md%02d", p)
			if err := os.MkdirAll(filepath.Join(dir, slug), 0o755); err != nil {
				t.Fatal(err)
			}
			raw := fmt.Sprintf("slug: %s\ndisplay_name: %s\nid_prefix: %s\ncreated_at: %s\nupdated_at: %s\n", slug, slug, model.ProjectPrefix(slug), base.Format(time.RFC3339), base.Format(time.RFC3339))
			if err := os.WriteFile(filepath.Join(dir, slug, "project.yaml"), []byte(raw), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < files; i++ {
			proj := fmt.Sprintf("md%02d", i%10)
			id := model.FormatTicketID(proj, i/10+1)
			slug := "ticket-" + strconv.Itoa(i)
			td := filepath.Join(dir, proj, id+"-"+slug)
			if err := os.MkdirAll(td, 0o755); err != nil {
				t.Fatal(err)
			}
			writeTicketMD(t, filepath.Join(td, "ticket.md"), model.Ticket{
				ID: id, Slug: slug, Project: proj, Kind: "bug", Status: "open", Title: "Reindex " + strconv.Itoa(i),
				Priority: "normal", Reporter: "scale", CreatedAt: base, UpdatedAt: base,
			}, "reindex body")
		}
		var loadDur, rebuildDur time.Duration
		cpuStart, cpuOK0 := processCPUTime()
		start := time.Now()
		bundles, err := st.LoadAll()
		loadDur = time.Since(start)
		cpuMid, cpuOK1 := processCPUTime()
		if err != nil {
			t.Fatalf("LoadAll: %v", err)
		}
		projects, err := st.ListProjects()
		if err != nil {
			t.Fatalf("ListProjects: %v", err)
		}
		cpuStart2, cpuOK2 := processCPUTime()
		start = time.Now()
		_, count, err := idx.Rebuild(projects, bundles)
		rebuildDur = time.Since(start)
		cpuEnd, cpuOK3 := processCPUTime()
		if err != nil {
			t.Fatalf("Rebuild: %v", err)
		}
		if count != files || len(bundles) != files {
			t.Fatalf("reindexed %d (bundles %d), want %d", count, len(bundles), files)
		}
		loadCPU, loadOK := cpuMid-cpuStart, cpuOK0 && cpuOK1
		rebuildCPU, rebuildOK := cpuEnd-cpuStart2, cpuOK2 && cpuOK3
		t.Logf("markdown reindex %d files: LoadAll=%v cpu_best=%s cpu_median=%s Rebuild=%v cpu_best=%s cpu_median=%s",
			files,
			loadDur.Round(time.Millisecond), cpuCell(loadCPU.Round(time.Millisecond), loadOK), cpuCell(loadCPU.Round(time.Millisecond), loadOK),
			rebuildDur.Round(time.Millisecond), cpuCell(rebuildCPU.Round(time.Millisecond), rebuildOK), cpuCell(rebuildCPU.Round(time.Millisecond), rebuildOK))
	})
}
