// Package app is the Wails binding layer — the only place (besides main.go) that
// is aware of Wails. It adapts the pure-Go engine/config/logging packages to the
// method + event surface the Svelte frontend consumes.
package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
	"github.com/chinadong/socknet/internal/core/flowlog"
	"github.com/chinadong/socknet/internal/core/tunstack"
	"github.com/chinadong/socknet/internal/engine"
	"github.com/chinadong/socknet/internal/logging"
	"github.com/chinadong/socknet/internal/tray"
	"github.com/chinadong/socknet/internal/update"
	"github.com/chinadong/socknet/internal/version"
)

// publicIPEndpoint is queried (through a proxy) to report the exit IP.
const publicIPEndpoint = "https://www.chinadong.net/api/getip"

// App is bound into the frontend by Wails; its exported methods become callable
// from JavaScript.
type App struct {
	ctx        context.Context
	store      *config.Store
	log        *logging.Ring
	supervisor *engine.Supervisor
	events     *eventEmitter

	// updateMu guards lastUpdate, the cached result of the most recent release
	// check. The startup check runs in the background, so the frontend reads the
	// result here (GetUpdateStatus) instead of racing the event that announces it.
	updateMu   sync.Mutex
	lastUpdate UpdateInfo

	// trayMu guards sysTray, which is created in Startup but read by the
	// supervisor's status ticker goroutine (pushStatus). quitting flips when the
	// user picks 退出 in the tray menu, so BeforeClose lets that close through
	// instead of hiding the window again.
	trayMu   sync.Mutex
	sysTray  *tray.Tray
	trayIcon []byte
	quitting atomic.Bool
}

// New constructs the App with its config store, log ring, and supervisor.
// trayIcon is the ICO shown in the system tray (may be nil to skip the icon).
func New(trayIcon []byte) (*App, error) {
	store, err := config.NewStore()
	if err != nil {
		return nil, err
	}
	log := logging.NewRing(1000)
	ev := newEventEmitter(log)
	a := &App{store: store, log: log, events: ev, trayIcon: trayIcon}
	a.supervisor = engine.NewSupervisor(log, a.pushStatus)
	return a, nil
}

// pushStatus fans the supervisor's aggregated status out to the frontend
// (event) and to the tray menu.
func (a *App) pushStatus(status []engine.InstanceStatus) {
	a.events.instances(status)
	a.trayMu.Lock()
	t := a.sysTray
	a.trayMu.Unlock()
	if t != nil {
		t.Update(status)
	}
}

// Startup is called by Wails once the runtime context is ready.
func (a *App) Startup(ctx context.Context) {
	a.ctx = ctx
	a.events.bind(ctx)
	autoCheck := true
	if cfg, err := a.store.Load(); err == nil {
		a.supervisor.SetConfig(cfg)
		a.supervisor.DetailLog().SetEnabled(cfg.DetailStats)
		a.supervisor.DetailLog().SetSummaryLimit(cfg.DetailSummaryMax)
		autoCheck = !cfg.DisableUpdateCheck
	}
	t := tray.Start(a.trayIcon, version.Display(), tray.Actions{
		ShowWindow: a.showWindow,
		Quit:       a.quitFromTray,
		StartAll:   func() { _ = a.StartAll() },
		StopAll:    func() { _ = a.StopAll() },
		Toggle:     a.toggleInstance,
	})
	a.trayMu.Lock()
	a.sysTray = t
	a.trayMu.Unlock()
	if t.Active() {
		a.log.Info("系统托盘已启用：关闭窗口将最小化到托盘，托盘菜单可查看节点状态并启停")
	}
	a.log.Info("SockNet " + version.Display() + " ready")
	if autoCheck {
		// Off the startup path: a slow or unreachable GitHub must not delay the
		// window. The result is cached for GetUpdateStatus and announced by event.
		go a.CheckUpdate()
	}
}

// Shutdown is called by Wails on quit; it stops everything cleanly.
func (a *App) Shutdown(ctx context.Context) {
	a.trayMu.Lock()
	t := a.sysTray
	a.trayMu.Unlock()
	if t != nil {
		t.Stop()
	}
	a.supervisor.Shutdown()
}

// BeforeClose intercepts the window's close button: while the tray icon is
// active the window only hides to the tray (returns true = prevent close).
// Quitting from the tray menu, or running on a platform without a tray,
// closes for real.
func (a *App) BeforeClose(ctx context.Context) bool {
	a.trayMu.Lock()
	t := a.sysTray
	a.trayMu.Unlock()
	if a.quitting.Load() || t == nil || !t.Active() {
		return false
	}
	wailsruntime.WindowHide(ctx)
	return true
}

// showWindow restores the main window from the tray.
func (a *App) showWindow() {
	if a.ctx == nil {
		return
	}
	wailsruntime.WindowShow(a.ctx)
	wailsruntime.WindowUnminimise(a.ctx)
}

// quitFromTray really exits: runtime.Quit posts a window close, so the
// quitting flag tells BeforeClose to let it through.
func (a *App) quitFromTray() {
	a.quitting.Store(true)
	if a.ctx != nil {
		wailsruntime.Quit(a.ctx)
	}
}

// toggleInstance flips one instance between running and stopped (tray click).
func (a *App) toggleInstance(id string) {
	state, _, ok := a.supervisor.InstanceState(id)
	if !ok {
		return
	}
	switch state {
	case core.StateRunning, core.StateStarting:
		if err := a.StopInstance(id); err != nil {
			a.log.Warn("托盘停止节点失败: " + err.Error())
		}
	default:
		if err := a.StartInstance(id); err != nil {
			a.log.Warn("托盘启动节点失败: " + err.Error())
		}
	}
}

// GetConfig returns the persisted configuration (defaults on first run) and
// refreshes the supervisor's view so status lists all instances.
func (a *App) GetConfig() (config.Config, error) {
	cfg, err := a.store.Load()
	if err == nil {
		a.supervisor.SetConfig(cfg)
	}
	return cfg, err
}

// SaveConfig validates, persists, and refreshes the supervisor's instance list.
func (a *App) SaveConfig(cfg config.Config) error {
	if err := a.store.Save(cfg); err != nil {
		return err
	}
	a.supervisor.SetConfig(cfg)
	a.supervisor.DetailLog().SetEnabled(cfg.DetailStats)
	a.supervisor.DetailLog().SetSummaryLimit(cfg.DetailSummaryMax)
	return nil
}

// SetDetailStats toggles the per-connection detail log and persists the choice.
// Turning it off stops recording but keeps what was already collected; the UI
// offers ClearDetailStats to discard it.
func (a *App) SetDetailStats(on bool) error {
	// Read-modify-write through the store's serialized Update so a concurrent
	// SaveConfig from the top bar cannot be overwritten by a stale snapshot.
	if _, err := a.store.Update(func(c *config.Config) { c.DetailStats = on }); err != nil {
		return err
	}
	a.supervisor.DetailLog().SetEnabled(on)
	if on {
		a.log.Info("detail statistics enabled (records destination hosts/URLs in memory)")
	} else {
		a.log.Info("detail statistics disabled")
	}
	return nil
}

// SetDetailSummaryMax sets and persists the cap on distinct destinations the
// detail summary accumulates. n <= 0 restores the default; values above the
// hard ceiling are clamped before persisting so the stored config reflects the
// effective value.
func (a *App) SetDetailSummaryMax(n int) error {
	if n < 0 {
		n = 0
	}
	if n > flowlog.MaxSummaryGroups {
		n = flowlog.MaxSummaryGroups
	}
	if _, err := a.store.Update(func(c *config.Config) { c.DetailSummaryMax = n }); err != nil {
		return err
	}
	a.supervisor.DetailLog().SetSummaryLimit(n)
	return nil
}

// GetDetailStats returns up to limit detail records, newest first. It returns an
// empty slice (never nil) so the frontend always gets a JSON array.
func (a *App) GetDetailStats(limit int) []flowlog.Record {
	recs := a.supervisor.DetailLog().Records(limit)
	if recs == nil {
		return []flowlog.Record{}
	}
	return recs
}

// GetDetailSummary returns one sorted, filtered page of the cumulative
// per-destination (host:port) aggregates. Unlike the detail ring these survive
// eviction: they keep accumulating until cleared or the app exits. Filtering,
// sorting, and truncation happen backend-side so a large summary is never
// serialized to the UI in full on every poll. Rows is never nil.
func (a *App) GetDetailSummary(limit int, sortBy string, desc bool, filter string) flowlog.SummaryPage {
	page := a.supervisor.DetailLog().QuerySummaries(filter, sortBy, desc, limit)
	if page.Rows == nil {
		page.Rows = []flowlog.Summary{}
	}
	return page
}

// ClearDetailStats discards every collected detail record.
func (a *App) ClearDetailStats() { a.supervisor.DetailLog().Clear() }

// ClearLogs empties the in-memory log ring. Proxy activity records destination
// hosts there independently of detail statistics, so clearing it is the only way
// to purge that retention.
func (a *App) ClearLogs() { a.log.Clear() }

// StartAll starts every enabled instance from the saved config.
func (a *App) StartAll() error {
	cfg, err := a.store.Load()
	if err != nil {
		return err
	}
	return a.supervisor.StartAll(cfg)
}

// StopAll stops every running instance.
func (a *App) StopAll() error {
	return a.supervisor.StopAll()
}

// StartInstance starts a single instance by ID (from the saved config).
func (a *App) StartInstance(id string) error {
	inst, err := a.instanceByID(id)
	if err != nil {
		return err
	}
	return a.supervisor.StartInstance(inst)
}

// StopInstance stops a single instance by ID.
func (a *App) StopInstance(id string) error {
	return a.supervisor.StopInstance(id)
}

// GetInstances returns the current aggregated status of all instances.
func (a *App) GetInstances() []engine.InstanceStatus {
	return a.supervisor.Status()
}

// TestUpstream probes an upstream config without affecting running instances.
// Configs that reference an auth account, or group members that reference lines
// by ID, are resolved against the saved config — so those must be saved before
// they can be tested (the secret lives in the account / referenced line, not in
// the config the UI passes here).
func (a *App) TestUpstream(u config.UpstreamConfig) TestResult {
	needsResolve := u.CredentialID != "" || (config.IsComposite(u.Type) && len(u.Members) == 0)
	if needsResolve {
		cfg, err := a.store.Load()
		if err != nil {
			return TestResult{OK: false, Error: err.Error()}
		}
		if u, err = cfg.ResolveUpstream(u); err != nil {
			return TestResult{OK: false, Error: err.Error()}
		}
	}
	if err := u.Validate(); err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	up, err := engine.BuildUpstream(u)
	if err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	if conn, ok := up.(core.Connector); ok {
		defer conn.Close()
	}
	// Per-hop budget: a chain's Check lazily establishes each session hop.
	ctx, cancel := context.WithTimeout(context.Background(), engine.ConnectTimeout(up, 15*time.Second))
	defer cancel()
	start := time.Now()
	if err := up.Check(ctx); err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	return TestResult{OK: true, LatencyMs: time.Since(start).Milliseconds()}
}

// GetVersion returns this build's version ("v0.3.0") for the UI's version badge.
func (a *App) GetVersion() string { return version.Display() }

// GetUpdateStatus returns the cached result of the last release check without
// touching the network. Before any check has run it reports only the current
// version (CheckedAt empty), which is what the UI shows on start.
func (a *App) GetUpdateStatus() UpdateInfo {
	a.updateMu.Lock()
	defer a.updateMu.Unlock()
	info := a.lastUpdate
	info.Current = version.Display()
	return info
}

// notesLimit caps the release body kept in memory / sent to the UI; the full
// text lives on the release page the user opens.
const notesLimit = 4000

// CheckUpdate queries GitHub for the latest release and compares it with this
// build. It never fails the caller: a network or API problem comes back in
// UpdateInfo.Error. The result is cached (GetUpdateStatus) and emitted as
// "update:result" so a background check reaches an already-loaded UI.
func (a *App) CheckUpdate() UpdateInfo {
	info := UpdateInfo{Current: version.Display(), CheckedAt: time.Now().Format(time.RFC3339)}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rel, err := update.Checker{}.Latest(ctx)
	if err != nil {
		info.Error = err.Error()
		info.URL = update.ReleasesPage
		a.log.Warn("检查更新失败: " + err.Error())
	} else {
		info.Latest = rel.Tag
		info.HasUpdate = version.IsNewer(version.Version, rel.Tag)
		info.URL = rel.URL
		if info.URL == "" {
			info.URL = update.ReleasesPage
		}
		info.Notes = rel.Notes
		if len(info.Notes) > notesLimit {
			info.Notes = info.Notes[:notesLimit] + "…"
		}
		if !rel.PublishedAt.IsZero() {
			info.PublishedAt = rel.PublishedAt.Format(time.RFC3339)
		}
		if info.HasUpdate {
			a.log.Info(fmt.Sprintf("有新版本 %s 可用（当前 %s）", rel.Tag, version.Display()))
		} else {
			a.log.Debug("已是最新版本 " + version.Display())
		}
	}

	a.updateMu.Lock()
	a.lastUpdate = info
	a.updateMu.Unlock()
	a.events.emit(evtUpdate, info)
	return info
}

// OpenURL opens a link in the user's default browser. Only http(s) is allowed —
// the URL reaches here from the UI, and other schemes can launch local handlers.
func (a *App) OpenURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("refusing to open non-http(s) URL")
	}
	if a.ctx == nil {
		return fmt.Errorf("runtime not ready")
	}
	wailsruntime.BrowserOpenURL(a.ctx, u.String())
	return nil
}

// GetRecentLogs returns up to n most-recent log entries for the log pane.
func (a *App) GetRecentLogs(n int) []core.LogEntry {
	return a.log.Recent(n)
}

// GetPlatform reports OS + TUN capability so the UI can gate the virtual-NIC UI.
func (a *App) GetPlatform() PlatformInfo {
	return PlatformInfo{
		OS:             runtime.GOOS,
		TunSupported:   tunstack.Supported(),
		IsAdmin:        tunstack.IsAdmin(),
		VaultSupported: config.VaultSupported(),
	}
}

// ListNetInterfaces enumerates up, non-loopback local interface addresses so
// the UI can offer them as upstream egress (outbound bind) choices. IPv4
// addresses are listed before IPv6 within each interface's address order.
func (a *App) ListNetInterfaces() []NetInterface {
	out := []NetInterface{}
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		var v4, v6 []NetInterface
		for _, ad := range addrs {
			ipnet, ok := ad.(*net.IPNet)
			if !ok || ipnet.IP.IsLoopback() || ipnet.IP.IsLinkLocalUnicast() {
				continue
			}
			ni := NetInterface{Name: ifc.Name, IP: ipnet.IP.String()}
			if ipnet.IP.To4() != nil {
				v4 = append(v4, ni)
			} else {
				v6 = append(v6, ni)
			}
		}
		out = append(out, v4...)
		out = append(out, v6...)
	}
	return out
}

// ListNetAdapters enumerates every local network adapter with its addresses for
// the dashboard's NIC panel. Unlike ListNetInterfaces it keeps down and loopback
// adapters (flagged, not hidden) so the list mirrors what the OS reports; up
// adapters that have an address are sorted first.
func (a *App) ListNetAdapters() []NetAdapter {
	out := []NetAdapter{}
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, ifc := range ifaces {
		ad := NetAdapter{
			Name:     ifc.Name,
			Index:    ifc.Index,
			MAC:      ifc.HardwareAddr.String(),
			MTU:      ifc.MTU,
			Up:       ifc.Flags&net.FlagUp != 0,
			Loopback: ifc.Flags&net.FlagLoopback != 0,
			IPv4:     []string{},
			IPv6:     []string{},
		}
		addrs, err := ifc.Addrs()
		if err == nil {
			for _, x := range addrs {
				ipnet, ok := x.(*net.IPNet)
				if !ok {
					continue
				}
				ones, _ := ipnet.Mask.Size()
				s := fmt.Sprintf("%s/%d", ipnet.IP.String(), ones)
				if ipnet.IP.To4() != nil {
					ad.IPv4 = append(ad.IPv4, s)
				} else {
					ad.IPv6 = append(ad.IPv6, s)
				}
			}
		}
		out = append(out, ad)
	}
	// Rank: addressed & up first, then up without address, then the rest —
	// keeping OS order within each rank so adapter indexes stay predictable.
	rank := func(ad NetAdapter) int {
		switch {
		case ad.Up && len(ad.IPv4)+len(ad.IPv6) > 0:
			return 0
		case ad.Up:
			return 1
		default:
			return 2
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	return out
}

// GetTunRoutePlan returns the routing commands for one instance's virtual NIC.
func (a *App) GetTunRoutePlan(id string) []string {
	return a.supervisor.RoutePlan(id)
}

// GetPublicIP fetches the public (exit) IP for one instance, through its proxy.
func (a *App) GetPublicIP(id string) IPResult {
	client, err := a.proxyClient(id, 12*time.Second)
	if err != nil {
		return IPResult{Error: err.Error()}
	}
	_, ipURLs := a.probeEndpoints()
	r := measureIP(client, ipURLs)
	a.logIP(a.lineLabel(id), r)
	return r
}

// RunSpeedTest measures latency + download throughput for one instance's proxy.
func (a *App) RunSpeedTest(id string) SpeedResult {
	client, err := a.proxyClient(id, 45*time.Second)
	if err != nil {
		return SpeedResult{Error: err.Error()}
	}
	dlURLs, _ := a.probeEndpoints()
	r := measureSpeed(client, dlURLs)
	a.logSpeed(a.lineLabel(id), r)
	return r
}

// GetHopPublicIP fetches the exit IP measured through a chain line — the
// cumulative path up to hop `hop` (hop >= 0) or the whole chain (hop == -1). It
// builds a throwaway upstream, so it works whether or not the line is running.
func (a *App) GetHopPublicIP(id string, hop int) IPResult {
	up, cleanup, err := a.buildHopUpstream(id, hop, 12*time.Second)
	if err != nil {
		r := IPResult{Error: err.Error()}
		a.logIP(a.hopLabel(id, hop), r)
		return r
	}
	defer cleanup()
	_, ipURLs := a.probeEndpoints()
	r := measureIP(upstreamClient(up, 12*time.Second), ipURLs)
	a.logIP(a.hopLabel(id, hop), r)
	return r
}

// RunHopSpeedTest measures latency + download throughput through a chain line —
// the cumulative path up to hop `hop` (hop >= 0) or the whole chain (hop == -1),
// via a throwaway upstream.
func (a *App) RunHopSpeedTest(id string, hop int) SpeedResult {
	up, cleanup, err := a.buildHopUpstream(id, hop, 45*time.Second)
	if err != nil {
		r := SpeedResult{Error: err.Error()}
		a.logSpeed(a.hopLabel(id, hop), r)
		return r
	}
	defer cleanup()
	dlURLs, _ := a.probeEndpoints()
	r := measureSpeed(upstreamClient(up, 45*time.Second), dlURLs)
	a.logSpeed(a.hopLabel(id, hop), r)
	return r
}

// buildHopUpstream resolves the chain line id and builds a throwaway upstream to
// probe it. hop == -1 builds the whole chain; hop >= 0 builds the *cumulative*
// prefix through hops 0..hop, i.e. the real path up to and including that node.
// (A later hop is usually reachable only through the earlier ones — the landing
// server may live on the jump host — so probing a hop in isolation from the local
// machine would wrongly fail. Measuring the prefix always works when the chain
// does, and comparing consecutive nodes reveals which hop adds the latency.)
// The returned cleanup closes any session the upstream opened.
func (a *App) buildHopUpstream(id string, hop int, connectTimeout time.Duration) (core.Upstream, func(), error) {
	inst, err := a.instanceByID(id)
	if err != nil {
		return nil, nil, err
	}
	if inst.Upstream.Type != config.UpstreamChain {
		return nil, nil, fmt.Errorf("line %q is not a chain", id)
	}
	target := inst.Upstream // whole chain (hop < 0)
	if hop >= 0 {
		if hop >= len(inst.Upstream.Members) {
			return nil, nil, fmt.Errorf("hop %d out of range (chain has %d hops)", hop, len(inst.Upstream.Members))
		}
		// Cumulative prefix: a chain of hops 0..hop (carries the chain's egress NIC).
		target.Members = inst.Upstream.Members[:hop+1]
		target.MemberIDs = nil // Members drives BuildUpstream; avoid a stale ID list
	}
	up, err := engine.BuildUpstream(target)
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() {}
	if conn, ok := up.(core.Connector); ok {
		// connectTimeout is a per-hop budget; a prefix of N hops connects serially.
		ctx, cancel := context.WithTimeout(context.Background(), engine.ConnectTimeout(up, connectTimeout))
		defer cancel()
		if err := conn.Connect(ctx); err != nil {
			return nil, nil, err
		}
		cleanup = func() { _ = conn.Close() }
	}
	return up, cleanup, nil
}

// upstreamClient builds an HTTP client that dials directly through an upstream
// (no local listener needed), used to measure a hop / chain not tied to a port.
func upstreamClient(up core.Upstream, timeout time.Duration) *http.Client {
	return &http.Client{
		Transport: &http.Transport{DialContext: up.DialContext},
		Timeout:   timeout,
	}
}

// Built-in probe targets, tried in order. Domestic-reachable endpoints come
// first so the probe still works when the proxy exits inside mainland China;
// international ones remain as fallbacks for exits abroad. A user can prepend a
// custom target via Config.SpeedTestURL / Config.IPCheckURL.
var (
	defaultLatencyTargets = []string{
		"https://www.baidu.com/favicon.ico",    // domestic, tiny
		"https://www.gstatic.com/generate_204", // international 204
	}
	defaultDownloadTargets = []string{
		"https://speed.cloudflare.com/__down?bytes=20000000", // works from exits abroad; domestic exits should set Config.SpeedTestURL
	}
	defaultIPTargets = []string{
		publicIPEndpoint,        // chinadong.net, domestic
		"https://4.ipw.cn",      // domestic, returns plain IP
		"https://api.ipify.org", // international fallback
	}
)

// probeEndpoints returns the download-speed and IP-check target lists, with any
// user-configured URL tried first, then the built-in defaults.
func (a *App) probeEndpoints() (dlURLs, ipURLs []string) {
	cfg, _ := a.store.Load()
	if cfg.SpeedTestURL != "" {
		dlURLs = append(dlURLs, cfg.SpeedTestURL)
	}
	dlURLs = append(dlURLs, defaultDownloadTargets...)
	if cfg.IPCheckURL != "" {
		ipURLs = append(ipURLs, cfg.IPCheckURL)
	}
	ipURLs = append(ipURLs, defaultIPTargets...)
	return dlURLs, ipURLs
}

// measureIP queries the IP endpoints through client, in order, until one returns
// a plain-text IP.
func measureIP(client *http.Client, endpoints []string) IPResult {
	var lastErr error
	for _, ep := range endpoints {
		req, err := http.NewRequest(http.MethodGet, ep, nil)
		if err != nil { // user-configured endpoint may be malformed
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "curl/8")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		resp.Body.Close()
		ip := strings.TrimSpace(string(body))
		if resp.StatusCode == http.StatusOK && ip != "" {
			return IPResult{IP: ip}
		}
		lastErr = fmt.Errorf("%s returned %d", ep, resp.StatusCode)
	}
	msg := "所有出口 IP 查询端点均不可达"
	if lastErr != nil {
		msg = lastErr.Error()
	}
	return IPResult{Error: msg}
}

// measureSpeed measures latency + download throughput through client. It tries
// each download target in order until one delivers data; a Range request caps
// the download at ~20MB so any large file (even one that ignores the range and
// streams the whole thing) works as a target.
func measureSpeed(client *http.Client, dlURLs []string) SpeedResult {
	latencyMs := measureLatency(client)

	const capBytes = 20_000_000
	var lastErr error
	for _, u := range dlURLs {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil { // user-configured target may be malformed
			lastErr = err
			continue
		}
		req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", capBytes-1))
		req.Header.Set("User-Agent", "curl/8")
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		// 200 (range ignored) or 206 (range honored) both carry a body to time.
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			lastErr = fmt.Errorf("%s HTTP %d", u, resp.StatusCode)
			resp.Body.Close()
			continue
		}
		start := time.Now()
		n, _ := io.CopyN(io.Discard, resp.Body, capBytes) // stops at cap or EOF; timeout caps slow links
		elapsed := time.Since(start).Seconds()
		resp.Body.Close()
		if n <= 0 {
			lastErr = fmt.Errorf("%s 无数据", u)
			continue
		}
		mbps := 0.0
		if elapsed > 0 {
			mbps = float64(n) * 8 / elapsed / 1_000_000
		}
		return SpeedResult{DownloadMbps: mbps, LatencyMs: latencyMs, Bytes: n}
	}
	msg := "所有测速目标均不可达"
	if lastErr != nil {
		msg = lastErr.Error()
	}
	return SpeedResult{LatencyMs: latencyMs, Error: msg}
}

// measureLatency returns the time to the first responding latency target (ms),
// or 0 if none respond.
func measureLatency(client *http.Client) int64 {
	for _, u := range defaultLatencyTargets {
		start := time.Now()
		resp, err := client.Get(u)
		if err != nil {
			continue
		}
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if resp.StatusCode < 400 {
			return time.Since(start).Milliseconds()
		}
	}
	return 0
}

// lineLabel / hopLabel name a probe target for the log panel. It reads the saved
// config so a not-running line still gets its name.
func (a *App) lineLabel(id string) string {
	if cfg, err := a.store.Load(); err == nil {
		for _, inst := range cfg.Instances {
			if inst.ID == id && inst.Name != "" {
				return inst.Name
			}
		}
	}
	return id
}

func (a *App) hopLabel(id string, hop int) string {
	name := a.lineLabel(id)
	if hop < 0 {
		return name + " 整链"
	}
	return fmt.Sprintf("%s 第%d跳(累计)", name, hop+1)
}

// logSpeed / logIP record a probe outcome in the shared log ring so these
// out-of-band probes (which do not pass through a running proxy's listener) are
// still visible in the log panel.
func (a *App) logSpeed(what string, r SpeedResult) {
	if r.Error != "" {
		a.log.Warn(fmt.Sprintf("[测速] %s 失败：%s", what, r.Error))
		return
	}
	a.log.Info(fmt.Sprintf("[测速] %s：%.1f Mbps · %d ms", what, r.DownloadMbps, r.LatencyMs))
}

func (a *App) logIP(what string, r IPResult) {
	if r.Error != "" {
		a.log.Warn(fmt.Sprintf("[出口IP] %s 获取失败：%s", what, r.Error))
		return
	}
	a.log.Info(fmt.Sprintf("[出口IP] %s：%s", what, r.IP))
}

// instanceByID loads the saved config and returns the instance with the given
// ID, with any group member references resolved.
func (a *App) instanceByID(id string) (config.Instance, error) {
	cfg, err := a.store.Load()
	if err != nil {
		return config.Instance{}, err
	}
	for _, inst := range cfg.Instances {
		if inst.ID == id {
			return cfg.ResolveInstance(inst)
		}
	}
	return config.Instance{}, fmt.Errorf("instance %q not found", id)
}

// proxyClient builds an HTTP client routed through a running instance's proxy.
func (a *App) proxyClient(id string, timeout time.Duration) (*http.Client, error) {
	state, inst, ok := a.supervisor.InstanceState(id)
	if !ok {
		return nil, fmt.Errorf("instance %q not found", id)
	}
	if state != core.StateRunning {
		return nil, fmt.Errorf("instance is not running")
	}
	u := &url.URL{Scheme: "http", Host: inst.Listen.DialAddr()}
	if inst.Listen.Auth != nil {
		u.User = url.UserPassword(inst.Listen.Auth.Username, inst.Listen.Auth.Password)
	}
	return &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(u)},
		Timeout:   timeout,
	}, nil
}
