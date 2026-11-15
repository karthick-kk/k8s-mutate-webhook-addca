// handlers_ui.go serves the server-rendered UI beyond the shell: the overview
// page's polled summary fragment (task 3), the namespaces page's table
// fragments (task 4: rows, row toggle, per-namespace drawer) and the
// workloads page's fragments (task 5: filtered rows, YAML drawer). Page
// handlers stay in dashboard.go; write handlers live in handlers_write.go,
// reads in handlers_read.go.
package dashboard

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/yaml"

	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/dashboard/web"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/inventory"
	"github.com/karthick-kk/k8s-mutate-webhook-addca/pkg/nsconfig"
)

// counterRow is one row of the webhook health card's decision table: a
// "Kind/decision" counter split for template rendering, with the chip variant
// precomputed (Go side) so the template needs no helper funcs.
type counterRow struct {
	Kind      string
	Decision  string
	Count     uint64
	ChipClass string
}

// healthView aggregates the decision counters for the health card: totals
// plus the per-kind/decision rows, sorted for deterministic rendering.
type healthView struct {
	Total    uint64
	Injected uint64
	Errors   uint64
	Rows     []counterRow
}

// decisionChipClass maps an admission decision to its reserved semantic chip
// variant (DESIGN.md usage rules: green = protected/ok, red = missing/error,
// gray = excluded/disabled). Unknown decisions stay neutral — never invent a
// semantic for them.
func decisionChipClass(decision string) string {
	switch decision {
	case "injected":
		return "chip-success"
	case "missing", "error":
		return "chip-danger"
	default: // excluded, noop, anything new
		return "chip-neutral"
	}
}

// newHealthView splits and aggregates the "Kind/decision" counters map.
func newHealthView(counters map[string]uint64) healthView {
	h := healthView{Rows: make([]counterRow, 0, len(counters))}
	for key, count := range counters {
		kind, decision, _ := strings.Cut(key, "/")
		h.Total += count
		switch decision {
		case "injected":
			h.Injected += count
		case "error":
			h.Errors += count
		}
		h.Rows = append(h.Rows, counterRow{
			Kind: kind, Decision: decision, Count: count,
			ChipClass: decisionChipClass(decision),
		})
	}
	sort.Slice(h.Rows, func(i, j int) bool {
		if h.Rows[i].Kind != h.Rows[j].Kind {
			return h.Rows[i].Kind < h.Rows[j].Kind
		}
		return h.Rows[i].Decision < h.Rows[j].Decision
	})
	return h
}

// summaryFragmentData is the render model for the overview summary fragment:
// the stat-cards snapshot plus the derived webhook health view.
type summaryFragmentData struct {
	View   summaryView
	Health healthView
}

// summaryFragmentData builds the model shared by the overview page's inline
// render and the polled fragment endpoint — one source of truth, no extra
// JSON hop (task brief step 1).
func (s *Server) summaryFragmentData() *summaryFragmentData {
	v := s.summarySnapshot()
	return &summaryFragmentData{View: v, Health: newHealthView(v.DecisionCounters)}
}

// handleSummaryFragment serves the overview stat-cards row + webhook health
// card (or MAP engine banner) as an htmx HTML fragment; the overview page
// polls it every 5s via hx-trigger="every 5s". It renders the same
// "summary-cards" template the page inlines, computed from the same deps as
// /api/summary. Responses are no-store: every poll must be fresh.
func (s *Server) handleSummaryFragment(w http.ResponseWriter, r *http.Request) {
	tpl, ok := web.Page("overview")
	if !ok {
		// Unreachable while overview.html exists; guarded for template-set changes.
		writeError(w, http.StatusInternalServerError, "overview template missing")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = tpl.ExecuteTemplate(w, "summary-cards", s.summaryFragmentData())
}

// --- Namespaces page fragments (task 4) ---

// nsRowView is the render model for one namespaces-table row. Chip variants
// and the destructive-confirm sentence are precomputed here so the template
// needs no helper funcs (task-3 pattern); the confirm text bakes in the
// affected protected-workload count the guardrail requires.
type nsRowView struct {
	Name            string
	Enabled         bool
	StatusChip      string
	Protected       int
	ExclusionsCount int
	MountOverride   bool
	MountPathCount  int
	ReadOnly        bool
	ConfirmText     string
}

// nsDrawerView is the render model for the per-namespace drawer: the row's
// identity plus the settings the two editors act on. Warnings carries the
// namespace's annotation parse warnings (fail-open §6.3) so the drawer can
// explain why configured entries are missing from the lists.
type nsDrawerView struct {
	nsRowView
	Exclusions []string
	MountPaths []nsconfig.MountPath
	Warnings   []string
}

// nsRowViews maps the shared namespaceEntries rows to the table's render
// model. Disabled renders with the reserved neutral chip (gray = disabled);
// Enabled with success (green = ok).
func nsRowViews(entries []namespaceEntry, readOnly bool) []nsRowView {
	out := make([]nsRowView, 0, len(entries))
	for _, e := range entries {
		out = append(out, nsRowViewFor(e, readOnly))
	}
	return out
}

// nsRowViewFor builds one row view; ConfirmText is only set on enabled rows
// (the disable direction — the destructive one that must confirm).
func nsRowViewFor(e namespaceEntry, readOnly bool) nsRowView {
	v := nsRowView{
		Name:            e.Name,
		Enabled:         e.Enabled,
		StatusChip:      "chip-neutral",
		Protected:       e.Protected,
		ExclusionsCount: len(e.Exclusions),
		MountOverride:   e.MountOverride,
		MountPathCount:  len(e.MountPaths),
		ReadOnly:        readOnly,
	}
	if e.Enabled {
		v.StatusChip = "chip-success"
		v.ConfirmText = fmt.Sprintf(
			"Disable injection for %s? %d protected workload%s will stop receiving the trust bundle on next rollout.",
			e.Name, e.Protected, plural(e.Protected))
	}
	return v
}

// plural returns the workload noun suffix for a count ("1 workload",
// "2 workloads", "0 workloads").
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// nsDrawerViewFor builds the drawer render model from the namespace's shared
// row data.
func nsDrawerViewFor(e namespaceEntry, readOnly bool) nsDrawerView {
	return nsDrawerView{
		nsRowView:  nsRowViewFor(e, readOnly),
		Exclusions: e.Exclusions,
		MountPaths: e.MountPaths,
		Warnings:   e.Warnings,
	}
}

// renderFragment executes a page template set's fragment define with the
// shared headers the htmx swaps expect (fresh every response — no-store).
// Fragment defines live under templates/fragments/ and are parsed into every
// page's set, so any page set can render any fragment.
func renderFragment(w http.ResponseWriter, page, define string, data any) {
	tpl, ok := web.Page(page)
	if !ok {
		// Unreachable while the page template exists; guarded for template-set changes.
		writeError(w, http.StatusInternalServerError, page+" template missing")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = tpl.ExecuteTemplate(w, define, data)
}

// renderNsFragment executes a namespaces-page fragment define.
func renderNsFragment(w http.ResponseWriter, define string, data any) {
	renderFragment(w, "namespaces", define, data)
}

// handleNsRowsFragment serves the namespaces table's tbody content: one row
// per namespace (or the empty state when the cluster has none). The page
// renders skeleton rows and fetches this fragment via hx-trigger="load",
// giving the table its loading/empty/populated states (guardrail 7).
func (s *Server) handleNsRowsFragment(w http.ResponseWriter, r *http.Request) {
	renderNsFragment(w, "ns-rows", nsRowViews(s.namespaceEntries(), s.deps.ReadOnly))
}

// handleNsFragment dispatches /ui/fragments/namespaces/{name}/{action}:
// toggle (POST, cross-site guarded like the API write subtree it mutates
// through) and drawer (GET, a plain read). The rows fragment above is its own
// exact-match route.
func (s *Server) handleNsFragment(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/ui/fragments/namespaces/")
	name, action, found := strings.Cut(rest, "/")
	if !found || name == "" || action == "" {
		writeError(w, http.StatusNotFound, "unknown namespace fragment")
		return
	}
	switch action {
	case "toggle":
		if !requireMethod(w, r, http.MethodPost) {
			return
		}
		crossSiteGuard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handleNsToggleFragment(w, r, name)
		})).ServeHTTP(w, r)
	case "drawer":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		s.handleNsDrawerFragment(w, r, name)
	default:
		writeError(w, http.StatusNotFound, "unknown namespace fragment")
	}
}

// handleNsToggleFragment flips a namespace's enabled state through the same
// patchNamespaceEnable mutation the API endpoint uses and returns the updated
// row fragment. The row renders the target state directly: the informer cache
// may lag the patch by a tick, and the operator must see the result now.
// Errors keep the JSON error contract ({\"error\"}) so the client's toast can
// surface them; htmx does not swap non-2xx responses by default.
func (s *Server) handleNsToggleFragment(w http.ResponseWriter, r *http.Request, name string) {
	if !s.guardWrite(w, r, "namespace.toggle", name) {
		return // read-only answers 403 (the toggle is hidden server-side anyway)
	}
	entry, ok := s.namespaceEntry(name)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("namespace %q not found", name))
		return
	}
	enable := !entry.Enabled
	if err := s.patchNamespaceEnable(r, name, enable); err != nil {
		writePatchError(w, name, err)
		return
	}
	entry.Enabled = enable
	renderNsFragment(w, "ns-row", nsRowViewFor(entry, s.deps.ReadOnly))
}

// handleNsDrawerFragment serves the per-namespace drawer with the namespace's
// current exclusions and mount paths (the same settings snapshot /api/namespaces
// serves — no re-read of raw annotations). Task 5's Exclude action reuses this
// endpoint to open the same drawer pre-focused on the exclusions editor.
func (s *Server) handleNsDrawerFragment(w http.ResponseWriter, r *http.Request, name string) {
	entry, ok := s.namespaceEntry(name)
	if !ok {
		writeError(w, http.StatusNotFound, fmt.Sprintf("namespace %q not found", name))
		return
	}
	renderNsFragment(w, "ns-drawer", nsDrawerViewFor(entry, s.deps.ReadOnly))
}

// --- Workloads page (task 5) ---

// workloadKinds lists the five workload kinds the inventory tracks, in the
// filter dropdown's order.
var workloadKinds = []string{"Deployment", "StatefulSet", "DaemonSet", "Job", "CronJob"}

// restartableKinds are the app/v1 controllers that own pod templates — the
// only kinds a rollout restart applies to (spec §10.2).
var restartableKinds = map[string]bool{
	"Deployment":  true,
	"StatefulSet": true,
	"DaemonSet":   true,
}

// canonicalWorkloadKind maps a filter value to the dropdown's canonical kind
// spelling (the endpoints are case-insensitive; the controls must show the
// state the query uses). Unrecognized values mean "no filter".
func canonicalWorkloadKind(v string) string {
	for _, k := range workloadKinds {
		if strings.EqualFold(k, v) {
			return k
		}
	}
	return ""
}

// workloadStatusChip maps a workload status to its reserved semantic chip
// variant (DESIGN.md usage rules: green = protected, red = missing, gray =
// excluded). Unknown statuses stay neutral — never invent a semantic.
func workloadStatusChip(st inventory.Status) string {
	switch st {
	case inventory.StatusProtected:
		return "chip-success"
	case inventory.StatusMissing:
		return "chip-danger"
	default: // excluded, anything new
		return "chip-neutral"
	}
}

// workloadRowView is the render model for one workloads-table row. Chip
// variant, confirm sentence, tooltip and action URLs are precomputed here so
// the template needs no helper funcs (task-3/4 pattern).
type workloadRowView struct {
	Kind        string
	Name        string
	Namespace   string
	Status      string
	StatusChip  string
	Age         string
	Restartable bool
	Tooltip     string
	ConfirmText string
	RestartPath string
	ExcludePath string
	YamlPath    string
	ReadOnly    bool
}

// workloadRowViews maps a filtered inventory snapshot to the table's render
// model. ReadOnly hides the restart/exclude actions server-side (template
// level); the YAML viewer is a read and stays.
func workloadRowViews(wls []inventory.Workload, readOnly bool, now time.Time) []workloadRowView {
	out := make([]workloadRowView, 0, len(wls))
	for _, wl := range wls {
		v := workloadRowView{
			Kind:        wl.Kind,
			Name:        wl.Name,
			Namespace:   wl.Namespace,
			Status:      string(wl.Status),
			StatusChip:  workloadStatusChip(wl.Status),
			Age:         ageString(wl.Created, now),
			Restartable: restartableKinds[wl.Kind],
			ReadOnly:    readOnly,
			ExcludePath: "/ui/fragments/namespaces/" + wl.Namespace + "/drawer",
			YamlPath:    "/ui/fragments/workload/" + wl.Kind + "/" + wl.Namespace + "/" + wl.Name + "/yaml",
		}
		if v.Restartable {
			v.RestartPath = "/api/workloads/" + wl.Kind + "/" + wl.Namespace + "/" + wl.Name + "/restart"
			v.ConfirmText = fmt.Sprintf(
				"Restart rollout of %s %s in %s? Pods will be replaced.",
				wl.Kind, wl.Name, wl.Namespace)
		} else {
			v.Tooltip = "Restart is available for Deployment, StatefulSet and DaemonSet"
		}
		out = append(out, v)
	}
	return out
}

// ageString renders a kubectl-style age ("40s", "5m", "3h", "12d") from the
// workload's creation time. A zero timestamp (unset field) renders as an em
// dash rather than a nonsensical number; a future one clamps to 0s.
func ageString(t, now time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// handleWorkloadRowsFragment serves the workloads table's tbody content: the
// /api/workloads snapshot narrowed by the same query filters through the same
// filterWorkloads helper (the filter bar's params are proxied server-side, so
// the UI never duplicates the filter logic). The page renders skeleton rows
// and fetches this fragment via hx-trigger="load", giving the table its
// loading/empty/populated states (guardrail 7).
func (s *Server) handleWorkloadRowsFragment(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	var wls []inventory.Workload
	if s.deps.Inventory != nil {
		wls = filterWorkloads(s.deps.Inventory.Workloads(),
			query.Get("kind"), query.Get("namespace"), query.Get("status"), query.Get("q"))
	}
	renderFragment(w, "workloads", "workload-rows",
		workloadRowViews(wls, s.deps.ReadOnly, time.Now()))
}

// workloadPageData is the Workloads page's server-rendered filter state: the
// URL params (?status=Missing&namespace=… — the overview drift card
// deep-links here) preselect the filter bar and bake into the first rows
// fetch. Unrecognized kind/status values — and namespaces the resolver does
// not know — normalize to "no filter" so the controls always show the state
// the rows query actually uses.
type workloadPageData struct {
	Kind       string
	Namespace  string
	Status     string
	Q          string
	RowsURL    string
	Namespaces []string
}

// workloadsPageData builds the page's filter model from the URL params.
func (s *Server) workloadsPageData(query url.Values) *workloadPageData {
	d := &workloadPageData{
		Kind:      canonicalWorkloadKind(query.Get("kind")),
		Namespace: query.Get("namespace"),
		Status:    strings.ToLower(query.Get("status")),
		Q:         query.Get("q"),
	}
	if _, ok := statusFilters[d.Status]; !ok {
		d.Status = "" // unknown status chip states mean "no filter"
	}
	for _, e := range s.namespaceEntries() {
		d.Namespaces = append(d.Namespaces, e.Name)
	}
	if d.Namespace != "" && !slices.Contains(d.Namespaces, d.Namespace) {
		d.Namespace = "" // ghost namespace: the dropdown stays honest (All)
	}
	vals := url.Values{}
	if d.Kind != "" {
		vals.Set("kind", d.Kind)
	}
	if d.Namespace != "" {
		vals.Set("namespace", d.Namespace)
	}
	if d.Status != "" {
		vals.Set("status", d.Status)
	}
	if d.Q != "" {
		vals.Set("q", d.Q)
	}
	d.RowsURL = "/ui/fragments/workloads"
	if len(vals) > 0 {
		d.RowsURL += "?" + vals.Encode()
	}
	return d
}

// --- Workload YAML drawer (task 5 step 1) ---

// errUnknownWorkloadKind marks a kind outside the five the inventory tracks.
var errUnknownWorkloadKind = errors.New("unknown workload kind")

// yamlDrawerView is the render model for the YAML viewer drawer; Error
// non-empty switches the drawer into its error state (NotFound and every
// other Get failure render the drawer, never an HTTP error — the htmx swap
// must land for the operator to see what happened).
type yamlDrawerView struct {
	Kind      string
	Name      string
	Namespace string
	YAML      string
	Error     string
	YamlURL   string
}

// workloadAPIVersions maps a tracked kind to the group-version its typed
// client reads — typed Get responses carry no TypeMeta, so the drawer's YAML
// is stamped with the kind's GVK the way kubectl -o yaml renders it.
var workloadAPIVersions = map[string]string{
	"Deployment":  "apps/v1",
	"StatefulSet": "apps/v1",
	"DaemonSet":   "apps/v1",
	"Job":         "batch/v1",
	"CronJob":     "batch/v1",
}

// workloadYAML fetches the live object through the typed client for its kind
// and renders it as YAML (sigs.k8s.io/yaml — already an apimachinery
// transitive dep). Server-side only: the dashboard's service account may read
// objects the browser client cannot.
func (s *Server) workloadYAML(ctx context.Context, kind, ns, name string) (string, error) {
	if s.deps.Client == nil {
		return "", errors.New("dashboard has no cluster client")
	}
	var obj runtime.Object
	var err error
	switch kind {
	case "Deployment":
		obj, err = s.deps.Client.AppsV1().Deployments(ns).Get(ctx, name, metav1.GetOptions{})
	case "StatefulSet":
		obj, err = s.deps.Client.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
	case "DaemonSet":
		obj, err = s.deps.Client.AppsV1().DaemonSets(ns).Get(ctx, name, metav1.GetOptions{})
	case "Job":
		obj, err = s.deps.Client.BatchV1().Jobs(ns).Get(ctx, name, metav1.GetOptions{})
	case "CronJob":
		obj, err = s.deps.Client.BatchV1().CronJobs(ns).Get(ctx, name, metav1.GetOptions{})
	default:
		return "", errUnknownWorkloadKind
	}
	if err != nil {
		return "", err
	}
	obj.GetObjectKind().SetGroupVersionKind(
		schema.FromAPIVersionAndKind(workloadAPIVersions[kind], kind))
	out, err := yaml.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// maxWorkloadYAMLBytes caps the YAML rendered into the drawer: a pathological
// object (multi-MB annotations, wildcard-grown specs) must not become
// megabytes of markup. Larger objects render their head plus a truncation
// notice — the full object stays a kubectl call away.
const maxWorkloadYAMLBytes = 256 * 1024

// truncateYAML cuts the rendered YAML at the last complete line that fits the
// cap and appends a YAML comment notice. Cutting after a '\n' byte is always
// at a rune boundary (UTF-8 continuation bytes never carry 0x0A).
func truncateYAML(y string) string {
	if len(y) <= maxWorkloadYAMLBytes {
		return y
	}
	head := y[:maxWorkloadYAMLBytes]
	if i := strings.LastIndexByte(head, '\n'); i > 0 {
		head = head[:i+1]
	}
	return head + "# … truncated at 256 KB — the live object is larger; use kubectl get -o yaml for the full content.\n"
}

// yamlErrorText renders the drawer error state's message: always names the
// object and, where useful, the action that fixes it (guardrail: empty/error
// states carry the fix).
func yamlErrorText(kind, ns, name string, err error) string {
	if errors.Is(err, errUnknownWorkloadKind) {
		return fmt.Sprintf("%s is not a workload kind the dashboard tracks — YAML is available for Deployment, StatefulSet, DaemonSet, Job and CronJob.", kind)
	}
	if apierrors.IsNotFound(err) {
		return fmt.Sprintf("%s %s/%s not found — it may have been deleted. Refresh the workloads list.", kind, ns, name)
	}
	return fmt.Sprintf("Could not load %s %s/%s — %v.", kind, ns, name, err)
}

// handleWorkloadFragment dispatches /ui/fragments/workload/{kind}/{ns}/{name}/{action};
// yaml is the only action (GET, a plain read of the live object).
func (s *Server) handleWorkloadFragment(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/ui/fragments/workload/")
	parts := strings.Split(rest, "/")
	if len(parts) != 4 || parts[3] != "yaml" || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		writeError(w, http.StatusNotFound, "unknown workload fragment")
		return
	}
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	kind, ns, name := parts[0], parts[1], parts[2]
	v := yamlDrawerView{
		Kind:      kind,
		Name:      name,
		Namespace: ns,
		YamlURL:   "/ui/fragments/workload/" + kind + "/" + ns + "/" + name + "/yaml",
	}
	y, err := s.workloadYAML(r.Context(), kind, ns, name)
	if err != nil {
		v.Error = yamlErrorText(kind, ns, name, err)
	} else {
		v.YAML = truncateYAML(y)
	}
	renderFragment(w, "workloads", "yaml-drawer", v)
}
