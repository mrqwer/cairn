package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mrqwer/cairn/v3/internal/knowledge"
	"github.com/mrqwer/cairn/v3/internal/ui"
	"github.com/mrqwer/cairn/v3/internal/view"
	"github.com/mrqwer/cairn/v3/internal/workspace/layout"
)

// The pages of spec §5 and §8.3: each screen of view.Load rendered by
// html/template, which escapes every value by its context. The page models
// below hold layout only: every word, state and count comes from view, and
// every data string passes ui.SafeLine (one line) or ui.SafeText (a code
// block) once more here, before the template escapes it.

//go:embed templates/*.html
var templateFS embed.FS

var pageTmpl = template.Must(template.New("pages").ParseFS(templateFS, "templates/*.html"))

// loadingAfter is how long a page waits for its data before it is sent
// with the loading state (spec §5.7); cairn.js then asks for the rest.
const loadingAfter = 150 * time.Millisecond

// words are the fixed labels of the frame, from view.
type words struct {
	Brand, NavLabel, NowLabel, Actions, Copy, Copied, ShowOnly, LogTitle, LogHide, LogShow, LogEmpty,
	Theme, Back, More, Wait, Help, HelpScreen, Fix, Layout, ShowPrefix string
}

var frameWords = words{
	Brand: view.Brand, NavLabel: view.WebNavLabel, NowLabel: view.WebNowLabel, Actions: view.WebActions,
	Copy: view.WebCopy, Copied: view.WebCopied, ShowOnly: view.WebShowOnly, LogTitle: view.CommandLogTitle,
	LogHide: view.WebLogHide, LogShow: view.WebLogShow, LogEmpty: view.WebLogEmpty, Theme: view.WebTheme,
	Back: view.WebBack, More: view.WebMore, Wait: view.WebWait, Help: view.HelpTitle, HelpScreen: view.HelpScreenKeys,
	Fix: view.FixPrefix, Layout: view.WebLayoutTitle, ShowPrefix: view.ShowPrefix,
}

// pageData is a whole page: the frame and its main.
type pageData struct {
	Title string
	CSS   string
	JS    string
	Icon  string
	Mark  template.HTML
	W     words
	Nav   []navLink
	Main  mainData
}

type navLink struct {
	Href, Title, Key string
	Current          bool
}

// mainData is <main>: what ?frag=main returns for a live swap.
type mainData struct {
	W        words
	Screen   string
	Busy     bool
	Loading  string
	WaitHref string
	Now      nowData
	S        *screenView
	Help     helpData
	Preview  *previewView // an action's page (actions.go)
	Job      *jobView     // a job's page (jobs.go)
}

type nowData struct {
	Label   string
	Parts   []nowLink
	Quiet   string
	Pending bool
}

type nowLink struct{ Href, Text, Tone string }

type pillView struct{ Text, Tone string }

type tabView struct {
	Href, Text string
	Current    bool
}

type problemView struct {
	Msg, Fix string
	Crit     bool
	Word     string
}

type cellView struct {
	Text  string
	Href  string
	Pills []pillView
}

type rowView struct {
	Cells     []cellView
	Sub       string
	Current   bool
	Extra     []pillView
	Cmds      []actionView
	CmdsLabel string
}

type panelView struct {
	Title string
	Rows  []rowView
}

type actionView struct {
	Label, Key, Command, Why string
	Copy, Copied             string
	Hook                     bool   // the bar binds Key to this action (cairn.js)
	Href, Run                string // the action's preview page, when the web runs it
}

type fieldView struct{ Label, Value string }

type sectionView struct {
	Title  string
	Lines  []string
	Code   string
	Pills  []pillView
	Banner *pillView
	Layout *nodeView
}

// nodeView is a window's split tree: a pane box, or a split of two.
type nodeView struct {
	Pane  *paneView
	Split string // right or down
	A, B  *nodeView
}

type paneView struct {
	Title, Run, Status, Class string
}

type detailView struct {
	Title    string
	Tabs     []tabView
	Fields   []fieldView
	Sections []sectionView
}

type formView struct {
	Action, Label, Value, Tab, Submit string
}

type screenView struct {
	Title      string
	Subtitle   string
	Header     *pillView
	Back       string
	Tabs       []tabView
	Chips      bool
	Filter     formView
	FetchHref  string
	FetchLabel string
	Problems   []problemView
	Columns    []string
	Rows       []rowView
	Empty      string
	MoreHref   string
	MoreLabel  string
	Panels     []panelView
	Detail     *detailView
	Actions    []actionView
	AsOf       string // "as of HH:MM:SS": shown when Stale, else for cairn.js
	Stale      bool   // a refresh failed: the data is AsOf
	Ran        string // Doctor: the age of the kept run shown
	RunsHere   bool   // actions the web runs link to their preview
}

type helpData struct {
	Global []view.KeyHelp
	Screen []actionView
}

// line is a one-line data string fit for a page.
func line(s string) string { return ui.SafeLine(s) }

// tone is t when it is one of the five pill classes, else idle.
func tone(t view.Tone) string {
	switch t {
	case view.ToneOK, view.ToneWarn, view.ToneCrit, view.ToneInfo, view.ToneIdle:
		return string(t)
	}
	return string(view.ToneIdle)
}

func pillOf(label string, st view.State) pillView {
	return pillView{Text: line(label), Tone: tone(st.Tone)}
}

// screenPath is /<screen>[/<id>] with q (only non-empty values).
func screenPath(id view.ScreenID, item string, q url.Values) string {
	p := "/" + string(id)
	if item != "" {
		p += "/" + url.PathEscape(item)
	}
	for k, vs := range q {
		if len(vs) == 0 || vs[0] == "" {
			delete(q, k)
		}
	}
	if len(q) > 0 {
		p += "?" + q.Encode()
	}
	return p
}

// hasRowDetail reports whether a row of screen id (tab) opens a detail.
func hasRowDetail(id view.ScreenID, tab string) bool {
	switch id {
	case view.ScreenWorkspaces, view.ScreenKnowledge, view.ScreenConfig, view.ScreenHistory:
		return true
	case view.ScreenTasks:
		return tab == "" || tab == view.TabTasks
	}
	return false
}

// paramsOf maps the query of a page to view.Params: ?tab=, ?q= (a filter;
// a search on Knowledge), ?more= and ?fetch=1.
func paramsOf(id view.ScreenID, item string, q url.Values) view.Params {
	p := view.Params{Tab: q.Get("tab"), ID: item, Fetch: q.Get("fetch") == "1"}
	if id == view.ScreenKnowledge {
		p.Query = q.Get("q")
	} else {
		p.Filter = q.Get("q")
	}
	if n, err := strconv.Atoi(q.Get("more")); err == nil && n > 0 {
		p.More = min(n, 100)
	}
	return p
}

// keep is the query that keeps the list as it is (tab and filter) when a
// row or tab is opened.
func keep(id view.ScreenID, p view.Params) url.Values {
	q := url.Values{}
	if id != view.ScreenWorkspaces && p.Tab != view.TabAll && p.Tab != view.TabTasks {
		q.Set("tab", p.Tab)
	}
	q.Set("q", p.Filter+p.Query)
	return q
}

// page answers GET /{screen}[/{id}].
func (s *Server) page(w http.ResponseWriter, r *http.Request) {
	id, ok := screenOf(r.PathValue("screen"))
	item, hasItem := r.PathValue("id"), strings.HasPrefix(strings.TrimPrefix(r.URL.Path, "/"+r.PathValue("screen")), "/")
	if !ok || hasItem && item == "" {
		s.notFoundPage(w)
		return
	}
	q := r.URL.Query()
	p := paramsOf(id, item, q)
	frag := q.Get("frag") == "main"
	wait := frag || q.Get("wait") == "1"
	// live=1 is a swap an event or the fallback poll asked for: it runs
	// no knowledge staleness check (on entry and r only, spec §9).
	md, err := s.mainOf(r.Context(), id, p, wait, frag && q.Get("live") == "1")
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		s.errLog.Printf("page %s: %v", id, err)
		s.errorPage(w, http.StatusInternalServerError, view.WebServerError)
		return
	}
	md.WaitHref = waitHref(r.URL)
	var buf bytes.Buffer
	if frag {
		err = pageTmpl.ExecuteTemplate(&buf, "main", md)
	} else {
		err = pageTmpl.ExecuteTemplate(&buf, "layout", s.frame(id, id.Title(), md))
	}
	if err != nil {
		s.errLog.Printf("page %s: %v", id, err)
		s.errorPage(w, http.StatusInternalServerError, view.WebServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// An id the loaded list does not have (a refused or missing note
	// ref, a gone project) is not found; the page says why.
	if md.S != nil && p.ID != "" && md.S.Detail == nil && len(md.S.Rows) > 0 {
		w.WriteHeader(http.StatusNotFound)
	}
	_, _ = w.Write(buf.Bytes())
}

// waitHref is u with wait=1 (and without frag): the page that waits for
// its data, for a browser without script.
func waitHref(u *url.URL) string {
	q := u.Query()
	q.Del("frag")
	q.Set("wait", "1")
	return u.EscapedPath() + "?" + q.Encode()
}

// frame is the page titled title around md, with screen id current in the
// nav ("" for none).
func (s *Server) frame(id view.ScreenID, title string, md mainData) pageData {
	nav := make([]navLink, len(view.Screens))
	for i, sc := range view.Screens {
		nav[i] = navLink{Href: entryHref(sc), Title: sc.Title(), Key: strconv.Itoa(i + 1), Current: sc == id}
	}
	return pageData{Title: view.WebPageTitle(title), CSS: StaticPath("cairn.css"), JS: StaticPath("cairn.js"),
		Icon: StaticPath("cairn.svg"), Mark: markSVG, W: frameWords, Nav: nav, Main: md}
}

// entryHref is the link that enters screen id: Doctor and Host run their
// probes on entry (spec §5.6), never on a timer.
func entryHref(id view.ScreenID) string {
	if id == view.ScreenDoctor || id == view.ScreenHost {
		return "/" + string(id) + "?fetch=1"
	}
	return "/" + string(id)
}

// loaded is a screen load's outcome.
type loaded struct {
	s   view.Screen
	err error
}

// errPanic is a screen load that panicked: that page fails, the server
// goes on.
var errPanic = errors.New("the screen could not be built")

// mainOf loads screen id and the Now line. Unless wait is set, a load
// that takes longer than loadingAfter gives the loading state instead.
// A live load of the Knowledge list skips the staleness check and keeps
// the last check's pills. An error is the request's end or a load that
// panicked.
func (s *Server) mainOf(ctx context.Context, id view.ScreenID, p view.Params, wait, live bool) (mainData, error) {
	md := mainData{W: frameWords, Screen: string(id)}
	lp := p // the params loaded: a kept doctor run loads as a run
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sc := make(chan loaded, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				s.errLog.Printf("screen %s: %v", id, rec)
				sc <- loaded{err: errPanic}
			}
		}()
		release, err := s.fetchSlot(ctx, p.Fetch)
		if err != nil {
			sc <- loaded{err: err}
			return
		}
		defer release()
		src := s.doctorSource(id, &lp)
		listOnly := live && id == view.ScreenKnowledge && p.ID == ""
		if listOnly {
			src = noStaleness{src}
		}
		scr, err := view.Load(ctx, src, id, lp)
		if err == nil && listOnly {
			scr = s.keptPills(p, scr)
		}
		sc <- loaded{scr, err}
	}()
	nc := make(chan view.NowInputs, 1)
	go func() { nc <- s.nowInputs(ctx) }()

	var timeout <-chan time.Time
	if !wait {
		t := time.NewTimer(s.loadWait)
		defer t.Stop()
		timeout = t.C
	}
	var got loaded
	select {
	case got = <-sc:
	case <-timeout:
		md.Busy, md.Loading = true, view.LoadingText(id)
		md.Now = s.nowOf(nil, false)
		return md, nil
	case <-ctx.Done():
		return md, ctx.Err()
	}
	if got.err != nil {
		return md, got.err
	}
	s.remember(id, p, got.s)
	var in view.NowInputs
	select {
	case in = <-nc:
	case <-ctx.Done():
		return md, ctx.Err()
	}
	md.Now = s.nowOf(&in, true)
	scr, at, stale := s.keepOrKept(id, p, got.s)
	md.S = screenModel(id, p, scr)
	if !at.IsZero() {
		md.S.AsOf, md.S.Stale = view.AsOf(at), stale
	}
	if id == view.ScreenDoctor && !p.Fetch && lp.Fetch {
		md.S.Ran = view.WebRanAgo(s.d.Source.Now(), at)
	}
	md.S.Actions = barOf(scr)
	md.S.RunsHere = !s.o.ReadOnly && s.d.Runner != nil
	if !md.S.RunsHere {
		noRuns(md.S)
	} else if id == view.ScreenConfig && p.ID != "" && md.S.Detail != nil && scr.Detail != nil {
		md.S.Detail.Sections = append(md.S.Detail.Sections, s.trustSections(ctx, scr.Detail.Actions)...)
	}
	md.Help = helpData{Global: view.WebKeys, Screen: md.S.Actions}
	return md, nil
}

// noRuns drops the preview links of v: on a read-only server, or one
// that cannot run cairn, every action stays a command block.
func noRuns(v *screenView) {
	drop := func(as []actionView) {
		for i := range as {
			as[i].Href = ""
		}
	}
	drop(v.Actions)
	for i := range v.Rows {
		drop(v.Rows[i].Cmds)
	}
	for i := range v.Panels {
		for j := range v.Panels[i].Rows {
			drop(v.Panels[i].Rows[j].Cmds)
		}
	}
}

// trustSections show, for an item a trust waits for, what cairn config
// trust --preview shows (its Preview, a read-only command) and where it
// is approved: on a terminal, never from the web (spec §10).
func (s *Server) trustSections(ctx context.Context, as []view.Action) []sectionView {
	i := slices.IndexFunc(as, func(a view.Action) bool { return a.ID == "config.trust" && a.Preview != nil })
	if i < 0 {
		return nil
	}
	out, code, err := s.d.Runner.Output(ctx, as[i].Preview, previewLimit, previewTimeout)
	var tp view.TrustPreviewJSON
	if err != nil || code != 0 || json.Unmarshal(out, &tp) != nil {
		return []sectionView{{Title: view.WebTrustTitle, Lines: []string{line(view.WebTrustWhere(as[i].Command()))}}}
	}
	var prompts []string
	hidden := false
	for _, r := range tp.Renderings {
		prompts = append(prompts, r.Prompt)
		hidden = hidden || r.Hidden
	}
	where := []string{line(view.WebTrustWhere(as[i].Command()))}
	if hidden {
		where = append([]string{view.TrustHiddenNote}, where...)
	}
	return []sectionView{{Title: view.WebTrustTitle, Code: pText(strings.Join(prompts, "\n"))}, {Lines: where}}
}

// doctorRun is the result of the last doctor run through this server.
type doctorRun struct {
	res []view.DoctorResult
	at  time.Time
}

// keptScreen is a screen's last good data, for the params it loaded with.
type keptScreen struct {
	p  view.Params
	s  view.Screen
	at time.Time
}

// doctorSource is the source screen id loads from with *p. A doctor run
// is kept as it returns; plain /doctor after one replays it (as a run at
// its time) instead of saying the checks have not run.
func (s *Server) doctorSource(id view.ScreenID, p *view.Params) view.Source {
	if id != view.ScreenDoctor {
		return s.d.Source
	}
	if p.Fetch {
		return doctorKeep{s.d.Source, s}
	}
	s.mu.Lock()
	run := s.doctorRun
	s.mu.Unlock()
	if run == nil {
		return s.d.Source
	}
	p.Fetch = true
	return doctorKept{s.d.Source, run}
}

// doctorKeep keeps the results of an unscoped run.
type doctorKeep struct {
	view.Source
	s *Server
}

func (d doctorKeep) Doctor(ctx context.Context, scope string) ([]view.DoctorResult, error) {
	res, err := d.Source.Doctor(ctx, scope)
	if err == nil && scope == "" {
		d.s.mu.Lock()
		d.s.doctorRun = &doctorRun{res: res, at: d.Now()}
		d.s.mu.Unlock()
	}
	return res, err
}

// doctorKept answers with a kept run, at its time.
type doctorKept struct {
	view.Source
	run *doctorRun
}

func (d doctorKept) Doctor(context.Context, string) ([]view.DoctorResult, error) {
	return d.run.res, nil
}
func (d doctorKept) Now() time.Time { return d.run.at }

// failedLoad reports whether sc only says it could not load: no data, a
// crit problem (as the TUI's model judges a refresh).
func failedLoad(sc view.Screen) bool {
	if len(sc.Rows) > 0 || sc.Detail != nil || len(sc.Panels) > 0 {
		return false
	}
	return slices.ContainsFunc(sc.Problems, func(pr view.Problem) bool { return pr.Crit })
}

// keepOrKept keeps sc as screen id's last good data for p, or, when sc
// failed and data for the same params is kept, is that data with sc's
// problems above it (stale). at is when the data shown was loaded.
func (s *Server) keepOrKept(id view.ScreenID, p view.Params, sc view.Screen) (view.Screen, time.Time, bool) {
	p.Fetch, p.More = false, 0
	at := sc.LoadedAt
	s.mu.Lock()
	defer s.mu.Unlock()
	if failedLoad(sc) {
		if k, ok := s.kept[id]; ok && k.p == p {
			old := k.s
			old.Problems = sc.Problems
			return old, k.at, true
		}
		return sc, time.Time{}, false
	}
	if !at.IsZero() {
		if s.kept == nil {
			s.kept = map[view.ScreenID]keptScreen{}
		}
		s.kept[id] = keptScreen{p: p, s: sc, at: at}
	}
	return sc, at, false
}

// noStaleness is a source whose staleness check finds nothing at once:
// the Knowledge list without its pills.
type noStaleness struct{ view.Source }

func (noStaleness) Staleness(context.Context, knowledge.Filter) (view.KnowledgeStatusJSON, error) {
	return view.KnowledgeStatusJSON{}, nil
}

// keptPills is sc, a Knowledge list loaded without the staleness check,
// with the check pills, keys and count of the data kept for the same
// params (by note); with none kept it has no count, so the Now line keeps
// the last check's.
func (s *Server) keptPills(p view.Params, sc view.Screen) view.Screen {
	p.Fetch, p.More = false, 0
	s.mu.Lock()
	k, ok := s.kept[view.ScreenKnowledge]
	s.mu.Unlock()
	if !ok || k.p != p {
		sc.StaleCount = nil
		return sc
	}
	prev := map[string]view.Row{}
	for _, r := range k.s.Rows {
		prev[r.ID] = r
	}
	rows := make([]view.Row, len(sc.Rows))
	for i, r := range sc.Rows {
		if old, ok := prev[r.ID]; ok {
			r.Pills, r.Actions = old.Pills, old.Actions
		}
		rows[i] = r
	}
	sc.Rows, sc.StaleCount = rows, k.s.StaleCount
	return sc
}

// fetchSlot holds the one on-demand load (doctor, usage, host probes) that
// may run at a time (spec §9); a load without fetch needs none.
func (s *Server) fetchSlot(ctx context.Context, fetch bool) (func(), error) {
	if !fetch {
		return func() {}, nil
	}
	select {
	case s.fetching <- struct{}{}:
		return func() { <-s.fetching }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// remember keeps what the Now line takes from a screen: the doctor
// verdict of a run, and the stale count of the whole knowledge root.
func (s *Server) remember(id view.ScreenID, p view.Params, sc view.Screen) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case id == view.ScreenDoctor && p.Fetch && sc.Header != nil:
		switch w := sc.Header.State.Word; w {
		case view.VerdictOK, view.VerdictAttention, view.VerdictBroken:
			at := sc.LoadedAt
			if at.IsZero() {
				at = s.d.Source.Now()
			}
			s.doctor = &view.DoctorVerdict{Word: w, At: at}
		}
	case id == view.ScreenKnowledge && sc.StaleCount != nil && sc.Tab == view.TabAll && p.Query == "" && p.ID == "":
		n := *sc.StaleCount
		s.stale = &n
	}
}

// nowInputs loads the parts of the Now line, each on its own: one that
// fails or panics is left out.
func (s *Server) nowInputs(ctx context.Context) view.NowInputs {
	var in view.NowInputs
	type part struct{ set func(*view.NowInputs) }
	loads := []func() func(*view.NowInputs){
		func() func(*view.NowInputs) {
			if st, err := s.d.Source.Agents(ctx); err == nil {
				return func(in *view.NowInputs) { in.Agents = &st }
			}
			return nil
		},
		func() func(*view.NowInputs) {
			if d, err := s.d.Source.Workspace(ctx); err == nil {
				return func(in *view.NowInputs) { in.Workspace = &d }
			}
			return nil
		},
		func() func(*view.NowInputs) {
			if d, err := s.d.Source.Tasks(ctx); err == nil {
				return func(in *view.NowInputs) { in.Tasks = &d }
			}
			return nil
		},
		func() func(*view.NowInputs) {
			if h, err := s.d.Source.Hub(ctx, false); err == nil {
				return func(in *view.NowInputs) { in.Hub = &h }
			}
			return nil
		},
	}
	ch := make(chan part, len(loads))
	for _, load := range loads {
		go func() {
			var set func(*view.NowInputs)
			defer func() {
				if recover() != nil {
					set = nil
				}
				ch <- part{set}
			}()
			set = load()
		}()
	}
	for range loads {
		if p := <-ch; p.set != nil {
			p.set(&in)
		}
	}
	return in
}

// nowOf is the Now line of in (nil: not loaded yet) with what this server
// remembers; complete reports that every input answered.
func (s *Server) nowOf(in *view.NowInputs, complete bool) nowData {
	var all view.NowInputs
	if in != nil {
		all = *in
	}
	s.mu.Lock()
	all.Doctor, all.Stale = s.doctor, s.stale
	s.mu.Unlock()
	n := view.NowLine(all, s.d.Source.Now())
	nd := nowData{Label: view.WebNowLabel}
	for _, p := range n.Parts {
		nd.Parts = append(nd.Parts, nowLink{Href: entryHref(p.Screen), Text: line(p.Text), Tone: tone(p.Tone)})
	}
	if len(nd.Parts) == 0 {
		if complete {
			nd.Quiet = view.AllQuiet
		} else {
			nd.Pending = true
			nd.Quiet = view.NowLoading
		}
	}
	return nd
}

// screenModel is the page model of screen sc loaded with p.
func screenModel(id view.ScreenID, p view.Params, sc view.Screen) *screenView {
	v := &screenView{Title: line(sc.Title), Subtitle: line(sc.Subtitle), Empty: line(sc.Empty)}
	if v.Title == "" {
		v.Title = id.Title()
	}
	if sc.Header != nil {
		pv := pillOf(sc.Header.Label, sc.Header.State)
		v.Header = &pv
	}
	kq := keep(id, p)
	if p.ID != "" {
		v.Back = screenPath(id, "", kq)
	}
	if id != view.ScreenWorkspaces {
		v.Chips = id == view.ScreenKnowledge
		for _, t := range sc.Tabs {
			q := url.Values{"tab": {t}}
			if id == view.ScreenKnowledge {
				q.Set("q", p.Query)
			}
			v.Tabs = append(v.Tabs, tabView{Href: screenPath(id, "", q), Text: line(t), Current: t == sc.Tab})
		}
	}
	v.Filter = formView{Action: "/" + string(id), Label: view.WebFilter, Value: line(p.Filter), Submit: view.WebFilter}
	if id == view.ScreenKnowledge {
		v.Filter.Label, v.Filter.Value, v.Filter.Submit = view.WebSearch, line(p.Query), view.WebSearch
	}
	if id != view.ScreenWorkspaces && sc.Tab != "" && sc.Tab != view.TabTasks && sc.Tab != view.TabAll {
		v.Filter.Tab = line(sc.Tab)
	}
	if label := view.WebFetchLabel(id, sc.Tab); label != "" {
		q := url.Values{"fetch": {"1"}}
		if id == view.ScreenTasks {
			q.Set("tab", sc.Tab)
		}
		v.FetchHref, v.FetchLabel = screenPath(id, "", q), label
	}
	for _, pr := range sc.Problems {
		pv := problemView{Msg: line(pr.Msg), Crit: pr.Crit, Word: view.WordWarn}
		if f := line(pr.Fix); f != "" {
			pv.Fix = view.FixPrefix + f
		}
		if pr.Crit {
			pv.Word = view.WordError
		}
		v.Problems = append(v.Problems, pv)
	}
	for _, c := range sc.Columns {
		v.Columns = append(v.Columns, line(c))
	}
	rowDetail := hasRowDetail(id, sc.Tab)
	for _, r := range sc.Rows {
		rv := rowOf(r, len(v.Columns), !rowDetail)
		if rowDetail && len(rv.Cells) > 0 {
			rv.Cells[0].Href = screenPath(id, r.ID, kq)
			rv.Current = r.ID == p.ID
		}
		// A doctor check leads to the screen that has its fixing action.
		if to, ok := view.DoctorJump(r.ID); ok && id == view.ScreenDoctor && len(rv.Cells) > 0 {
			rv.Cells[0].Href = entryHref(to)
		}
		v.Rows = append(v.Rows, rv)
	}
	if sc.More {
		q := keep(id, p)
		q.Set("more", strconv.Itoa(p.More+1))
		v.MoreHref, v.MoreLabel = screenPath(id, p.ID, q), view.WebMore
	}
	for _, pn := range sc.Panels {
		pv := panelView{Title: line(pn.Title)}
		for _, r := range pn.Rows {
			pv.Rows = append(pv.Rows, rowOf(r, 0, true))
		}
		v.Panels = append(v.Panels, pv)
	}
	if sc.Detail != nil {
		v.Detail = detailOf(id, p, sc)
	}
	return v
}

// rowOf is row r as cells: a cell that is the row's state word or a
// pill's label is drawn as that pill, a cell of all pill labels joined
// as each pill; pills not drawn in a cell follow the last one. cmds keeps
// the row's own actions (rows that open no detail).
func rowOf(r view.Row, cols int, cmds bool) rowView {
	rv := rowView{Sub: line(r.Sub)}
	shown := map[string]bool{}
	for i, c := range r.Cells {
		if cols > 0 && i >= cols {
			break
		}
		c = line(c)
		cv := cellView{Text: c}
		switch c {
		case "":
		case line(r.State.Word):
			cv.Pills = []pillView{pillOf(c, r.State)}
		default:
			labels := make([]string, len(r.Pills))
			for j, pl := range r.Pills {
				labels[j] = line(pl.Label)
				if labels[j] == c && cv.Pills == nil {
					cv.Pills = []pillView{pillOf(c, pl.State)}
					shown[pl.Label] = true
				}
			}
			if cv.Pills == nil && len(r.Pills) > 1 && c == strings.Join(labels, ", ") {
				for _, pl := range r.Pills {
					cv.Pills = append(cv.Pills, pillOf(pl.Label, pl.State))
					shown[pl.Label] = true
				}
			}
		}
		rv.Cells = append(rv.Cells, cv)
	}
	for len(rv.Cells) < cols {
		rv.Cells = append(rv.Cells, cellView{})
	}
	for _, pl := range r.Pills {
		if !shown[pl.Label] {
			rv.Extra = append(rv.Extra, pillOf(pl.Label, pl.State))
		}
	}
	if cmds {
		rv.Cmds, rv.CmdsLabel = actionViews(r.Actions), view.WebActions
	}
	return rv
}

// detailOf is the open detail of sc: on Workspaces with its window tabs.
func detailOf(id view.ScreenID, p view.Params, sc view.Screen) *detailView {
	d := sc.Detail
	dv := &detailView{Title: line(d.Title)}
	if id == view.ScreenWorkspaces {
		for _, t := range sc.Tabs {
			dv.Tabs = append(dv.Tabs, tabView{Href: screenPath(id, p.ID, url.Values{"tab": {t}}), Text: line(t), Current: t == sc.Tab})
		}
	}
	for _, f := range d.Fields {
		dv.Fields = append(dv.Fields, fieldView{Label: line(f.Label), Value: line(f.Value)})
	}
	for _, sec := range d.Sections {
		sv := sectionView{Title: line(sec.Title)}
		if sec.Banner != nil {
			b := pillOf(sec.Banner.Word, *sec.Banner)
			sv.Banner = &b
		}
		for _, pl := range sec.Pills {
			sv.Pills = append(sv.Pills, pillOf(pl.Label, pl.State))
		}
		if sec.Layout != nil {
			sv.Layout = nodeOf(sec.Layout.Tree, sec.Layout.Panes, 0)
		}
		if sec.Code {
			sv.Code = ui.SafeText(strings.Join(sec.Lines, "\n"))
		} else {
			for _, l := range sec.Lines {
				sv.Lines = append(sv.Lines, line(l))
			}
		}
		dv.Sections = append(dv.Sections, sv)
	}
	return dv
}

// maxDepth bounds the split tree drawn (a window has far fewer panes).
const maxDepth = 64

// nodeOf is split tree n over panes as boxes (nil when it cannot be drawn).
func nodeOf(n *layout.Node, panes []view.PaneBox, depth int) *nodeView {
	if n == nil || depth > maxDepth {
		return nil
	}
	if n.Split == "" {
		if n.Leaf < 1 || n.Leaf > len(panes) {
			return nil
		}
		b := panes[n.Leaf-1]
		class := ""
		switch {
		case b.State.Word == view.WordNotCreated:
			class = "missing"
		case b.State.Tone == view.ToneCrit:
			class = "dead"
		}
		return &nodeView{Pane: &paneView{Title: line(b.Title), Run: line(b.Run),
			Status: line(b.State.Word + " · " + b.RestartText()), Class: class}}
	}
	a, b := nodeOf(n.A, panes, depth+1), nodeOf(n.B, panes, depth+1)
	if a == nil || b == nil {
		return nil
	}
	dir := "right"
	if n.Split == "v" {
		dir = "down"
	}
	return &nodeView{Split: dir, A: a, B: b}
}

// actionViews are as as command blocks, with the reason one is disabled
// (on every surface, or on the web only) and, for one the web runs, the
// link to its preview (mainOf drops the links when nothing runs here).
func actionViews(as []view.Action) []actionView {
	var out []actionView
	for _, a := range as {
		why := a.Disabled
		if why == "" {
			why = a.WebDisabled
		}
		out = append(out, actionView{Label: line(a.Label), Key: line(a.Key), Command: ui.SafeText(a.Command()), Why: line(why),
			Copy: view.WebCopy, Copied: view.WebCopied, Href: runHref(a), Run: view.WebRun})
	}
	return out
}

// barOf is the action bar of sc: its own actions, then the detail's, each
// command once.
func barOf(sc view.Screen) []actionView {
	as := slices.Clone(sc.Actions)
	if sc.Detail != nil {
		as = append(as, sc.Detail.Actions...)
	}
	seen := map[string]bool{}
	var once []view.Action
	for _, a := range as {
		if c := a.Command(); !seen[c] {
			seen[c] = true
			once = append(once, a)
		}
	}
	// The bar's keys work on the page: the first action of a key shows
	// its command (cairn.js).
	out, keys := actionViews(once), map[string]bool{}
	for i, a := range out {
		if a.Key != "" && !keys[a.Key] {
			keys[a.Key], out[i].Hook = true, true
		}
	}
	return out
}

// notFoundPage answers an unknown page.
func (s *Server) notFoundPage(w http.ResponseWriter) {
	s.errorPage(w, http.StatusNotFound, view.WebNotFound)
}

// errorPage is the page of an error with code and msg.
func (s *Server) errorPage(w http.ResponseWriter, code int, msg string) {
	var buf bytes.Buffer
	if err := pageTmpl.ExecuteTemplate(&buf, "error", s.frame("", msg, mainData{W: frameWords, Loading: msg})); err != nil {
		http.Error(w, msg, code)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = w.Write(buf.Bytes())
}
