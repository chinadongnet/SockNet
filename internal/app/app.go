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
	"strings"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
	"github.com/chinadong/socknet/internal/core/flowlog"
	"github.com/chinadong/socknet/internal/core/tunstack"
	"github.com/chinadong/socknet/internal/engine"
	"github.com/chinadong/socknet/internal/logging"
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
}

// New constructs the App with its config store, log ring, and supervisor.
func New() (*App, error) {
	store, err := config.NewStore()
	if err != nil {
		return nil, err
	}
	log := logging.NewRing(1000)
	ev := newEventEmitter(log)
	a := &App{store: store, log: log, events: ev}
	a.supervisor = engine.NewSupervisor(log, ev.instances)
	return a, nil
}

// Startup is called by Wails once the runtime context is ready.
func (a *App) Startup(ctx context.Context) {
	a.ctx = ctx
	a.events.bind(ctx)
	if cfg, err := a.store.Load(); err == nil {
		a.supervisor.SetConfig(cfg)
		a.supervisor.DetailLog().SetEnabled(cfg.DetailStats)
	}
	a.log.Info("SockNet ready")
}

// Shutdown is called by Wails on quit; it stops everything cleanly.
func (a *App) Shutdown(ctx context.Context) {
	a.supervisor.Shutdown()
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

// GetDetailStats returns up to limit detail records, newest first. It returns an
// empty slice (never nil) so the frontend always gets a JSON array.
func (a *App) GetDetailStats(limit int) []flowlog.Record {
	recs := a.supervisor.DetailLog().Records(limit)
	if recs == nil {
		return []flowlog.Record{}
	}
	return recs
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
	needsResolve := u.CredentialID != "" || (u.Type == config.UpstreamGroup && len(u.Members) == 0)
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
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	if err := up.Check(ctx); err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	return TestResult{OK: true, LatencyMs: time.Since(start).Milliseconds()}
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
	endpoints := []string{publicIPEndpoint, "https://api.ipify.org"}
	var lastErr error
	for _, ep := range endpoints {
		req, _ := http.NewRequest(http.MethodGet, ep, nil)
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
	msg := "could not determine public IP"
	if lastErr != nil {
		msg = lastErr.Error()
	}
	return IPResult{Error: msg}
}

// RunSpeedTest measures latency + download throughput for one instance's proxy.
func (a *App) RunSpeedTest(id string) SpeedResult {
	client, err := a.proxyClient(id, 45*time.Second)
	if err != nil {
		return SpeedResult{Error: err.Error()}
	}

	var latencyMs int64
	start := time.Now()
	if resp, err := client.Get("https://www.gstatic.com/generate_204"); err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		latencyMs = time.Since(start).Milliseconds()
	}

	const wantBytes = 20_000_000
	dlStart := time.Now()
	resp, err := client.Get(fmt.Sprintf("https://speed.cloudflare.com/__down?bytes=%d", wantBytes))
	if err != nil {
		return SpeedResult{LatencyMs: latencyMs, Error: err.Error()}
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	elapsed := time.Since(dlStart).Seconds()
	if err != nil && n == 0 {
		return SpeedResult{LatencyMs: latencyMs, Error: err.Error()}
	}
	mbps := 0.0
	if elapsed > 0 {
		mbps = float64(n) * 8 / elapsed / 1_000_000
	}
	return SpeedResult{DownloadMbps: mbps, LatencyMs: latencyMs, Bytes: n}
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
