//go:build windows

package tunstack

import (
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"

	t2core "github.com/xjasonlyu/tun2socks/v2/core"
	tun2device "github.com/xjasonlyu/tun2socks/v2/core/device"
	"github.com/xjasonlyu/tun2socks/v2/core/device/tun"
	"github.com/xjasonlyu/tun2socks/v2/tunnel"
	"github.com/xjasonlyu/tun2socks/v2/tunnel/statistic"
	"golang.org/x/sys/windows"
	gvstack "gvisor.dev/gvisor/pkg/tcpip/stack"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
)

// Manager owns the Windows TUN device, the gVisor netstack, and the routing /
// DNS changes needed to steer the machine's traffic through it.
type Manager struct {
	log Logger

	mu      sync.Mutex
	dev     tun2device.Device
	stack   *gvstack.Stack
	tunnel  *tunnel.Tunnel // per-instance transport handler (own dialer)
	running bool
	undo    [][]string // recorded route/config commands to reverse on Stop
	plan    []string   // human-readable route commands (for the UI / manual mode)
	name    string
}

func New(log Logger) *Manager { return &Manager{log: log} }

// Supported reports whether TUN mode can run (always true on Windows builds).
func Supported() bool { return true }

// IsAdmin reports whether the current process is elevated.
func IsAdmin() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func (m *Manager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

// Start brings up the virtual NIC and routes all traffic through up. serverHosts
// are the upstream server hostnames/IPs, which are excluded from the tunnel (via
// bypass routes) to avoid a routing loop.
func (m *Manager) Start(up core.Upstream, tc config.TunConfig, serverHosts []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running {
		return errors.New("TUN is already running")
	}
	if !IsAdmin() {
		return errors.New("administrator privileges are required for virtual NIC mode; please run SockNet as administrator")
	}
	tc = tc.WithDefaults()

	// Resolve the upstream server addresses now, while normal routing still
	// works, so we can add bypass routes for them.
	bypass := resolveHosts(serverHosts)

	dev, err := tun.Open(tc.Name, uint32(tc.MTU))
	if err != nil {
		return fmt.Errorf("create Wintun adapter %q (is wintun.dll next to the exe and are you elevated?): %w", tc.Name, err)
	}

	// Each instance gets its OWN tunnel with its OWN dialer, so multiple virtual
	// NICs can route to different upstreams simultaneously (the global tunnel.T()
	// would force them all to share one dialer).
	tun2t := tunnel.New(newUpstreamProxy(up), statistic.DefaultManager)
	tun2t.ProcessAsync()

	st, err := t2core.CreateStack(&t2core.Config{
		LinkEndpoint:     dev,
		TransportHandler: tun2t,
	})
	if err != nil {
		tun2t.Close()
		dev.Close()
		return fmt.Errorf("create netstack: %w", err)
	}

	if err := m.configure(dev.Name(), tc, bypass); err != nil {
		m.undoRoutes()
		dev.Close() // close device before waiting on the stack (see Stop)
		st.Close()
		st.Wait()
		tun2t.Close()
		return err
	}

	m.dev = dev
	m.stack = st
	m.tunnel = tun2t
	m.name = dev.Name()
	m.running = true
	if tc.ManualRoute {
		m.log.Info(fmt.Sprintf("虚拟网卡已创建：%s —— 手动模式，未修改系统路由，请按「路由步骤」自行配置", dev.Name()))
	} else {
		m.log.Info(fmt.Sprintf("虚拟网卡已启用：%s (%s) —— 已接管系统路由，全部流量经上游转发", dev.Name(), tc.Address))
	}
	return nil
}

// Stop tears down routing changes, the netstack, and the adapter.
func (m *Manager) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.running {
		return nil
	}
	m.undoRoutes()
	// Close the device FIRST so the netstack's packet-read loop unblocks, then
	// close and wait on the stack. Closing the stack before the device makes
	// stack.Wait() hang forever on the still-blocked device read — which would
	// deadlock Stop and prevent any restart.
	if m.dev != nil {
		m.dev.Close()
	}
	if m.stack != nil {
		m.stack.Close()
		m.stack.Wait()
	}
	if m.tunnel != nil {
		m.tunnel.Close()
	}
	m.stack = nil
	m.dev = nil
	m.tunnel = nil
	m.running = false
	m.log.Info("virtual NIC down; original routing restored")
	return nil
}

// configure sets up routing for the virtual NIC.
//
// Manual mode (tc.ManualRoute): SockNet changes NOTHING on the system — it runs
// no netsh and no PowerShell — and only records the exact commands for the user
// to run. Automatic mode: assign the adapter IP + DNS and install the routes
// that send all traffic through the TUN, exempting the upstream server(s) with
// bypass routes so proxy traffic does not loop.
func (m *Manager) configure(name string, tc config.TunConfig, bypass []string) error {
	if tc.ManualRoute {
		m.plan = manualPlan(name, tc, bypass)
		m.log.Warn("手动模式：SockNet 未修改任何系统网络配置（未执行 netsh / PowerShell / route）。")
		m.log.Info("如需让流量走虚拟网卡，请在管理员命令行执行「路由步骤」中的命令。")
		return nil
	}

	gateway, err := defaultGateway()
	if err != nil {
		return fmt.Errorf("determine default gateway: %w", err)
	}

	// Assign the adapter address (retry: the adapter may need a moment to appear).
	var setErr error
	for attempt := 0; attempt < 10; attempt++ {
		setErr = run("netsh", "interface", "ip", "set", "address",
			"name="+name, "static", tc.Address, tc.Netmask)
		if setErr == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if setErr != nil {
		return fmt.Errorf("assign adapter IP: %w", setErr)
	}

	// Point the OS DNS for this adapter at our advertised resolver (queries are
	// tunneled as DNS-over-TCP through the upstream).
	if err := run("netsh", "interface", "ip", "set", "dns",
		"name="+name, "static", tc.DNS); err != nil {
		m.log.Warn("set adapter DNS failed: " + err.Error())
	}

	idx, err := adapterIndex(name)
	if err != nil {
		return fmt.Errorf("find adapter index: %w", err)
	}

	// Build the routing plan.
	type routeCmd struct {
		add      []string
		del      []string
		isBypass bool
	}
	var cmds []routeCmd
	// Bypass routes: upstream server traffic must go out the physical gateway,
	// not into the tunnel, or it would loop.
	for _, ip := range bypass {
		cmds = append(cmds, routeCmd{
			add:      []string{"route", "add", ip, "mask", "255.255.255.255", gateway, "metric", "1"},
			del:      []string{"route", "delete", ip},
			isBypass: true,
		})
	}
	// Default route via the TUN, expressed as two /1 routes so we override the
	// existing default without deleting it (auto-restored on adapter removal).
	for _, half := range [][2]string{{"0.0.0.0", "128.0.0.0"}, {"128.0.0.0", "128.0.0.0"}} {
		cmds = append(cmds, routeCmd{
			add: []string{"route", "add", half[0], "mask", half[1], tc.Address, "metric", "5", "if", idx},
			del: []string{"route", "delete", half[0], "mask", half[1], tc.Address},
		})
	}

	m.plan = m.plan[:0]
	for _, c := range cmds {
		m.plan = append(m.plan, strings.Join(c.add, " "))
	}

	for _, c := range cmds {
		// Best-effort pre-delete so a leftover route from an unclean prior run
		// (e.g. the app was killed) does not cause an "add" conflict.
		_ = run(c.del[0], c.del[1:]...)
		if err := run(c.add[0], c.add[1:]...); err != nil {
			if c.isBypass {
				// Non-fatal: the server may already be routed correctly.
				m.log.Warn(fmt.Sprintf("bypass route failed (%v): %v", c.add, err))
				continue
			}
			return fmt.Errorf("apply route %v: %w", c.add, err)
		}
		m.undo = append(m.undo, c.del)
	}
	m.log.Info("system routing now goes through the virtual NIC")
	return nil
}

// manualPlan builds the full command list for the user to run in manual mode.
// Gateway and interface index are placeholders (we run nothing to detect them).
// Every upstream server (all group members) gets its own bypass route so none
// of them loops back into the TUN adapter.
func manualPlan(name string, tc config.TunConfig, bypass []string) []string {
	plan := []string{
		fmt.Sprintf(`netsh interface ip set address name="%s" static %s %s`, name, tc.Address, tc.Netmask),
		fmt.Sprintf(`netsh interface ip set dns name="%s" static %s`, name, tc.DNS),
	}
	servers := bypass
	if len(servers) == 0 {
		servers = []string{"<上游服务器IP>"}
	}
	for _, server := range servers {
		plan = append(plan, fmt.Sprintf(`route add %s mask 255.255.255.255 <默认网关，ipconfig 查看> metric 1`, server))
	}
	plan = append(plan,
		fmt.Sprintf(`route add 0.0.0.0 mask 128.0.0.0 %s metric 5 if <网卡索引，Get-NetAdapter 查看>`, tc.Address),
		fmt.Sprintf(`route add 128.0.0.0 mask 128.0.0.0 %s metric 5 if <网卡索引>`, tc.Address),
	)
	return plan
}

// RoutePlan returns the route commands computed for the current/last session.
func (m *Manager) RoutePlan() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, len(m.plan))
	copy(out, m.plan)
	return out
}

func (m *Manager) undoRoutes() {
	// Reverse order so later additions are removed first.
	for i := len(m.undo) - 1; i >= 0; i-- {
		if err := run(m.undo[i][0], m.undo[i][1:]...); err != nil {
			m.log.Warn(fmt.Sprintf("undo %v failed: %v", m.undo[i], err))
		}
	}
	m.undo = nil
}

// resolveHosts turns hostnames into IPv4 addresses for bypass routes.
func resolveHosts(hosts []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range hosts {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if ip := net.ParseIP(h); ip != nil {
			if ip4 := ip.To4(); ip4 != nil && !seen[ip4.String()] {
				seen[ip4.String()] = true
				out = append(out, ip4.String())
			}
			continue
		}
		addrs, err := net.LookupHost(h)
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ip := net.ParseIP(a); ip != nil {
				if ip4 := ip.To4(); ip4 != nil && !seen[ip4.String()] {
					seen[ip4.String()] = true
					out = append(out, ip4.String())
				}
			}
		}
	}
	return out
}

// defaultGateway returns the current IPv4 default gateway (next hop of the
// lowest-metric 0.0.0.0/0 route).
func defaultGateway() (string, error) {
	out, err := psOutput(`(Get-NetRoute -DestinationPrefix '0.0.0.0/0' -ErrorAction SilentlyContinue | ` +
		`Where-Object { $_.NextHop -ne '0.0.0.0' } | Sort-Object RouteMetric | Select-Object -First 1).NextHop`)
	if err != nil {
		return "", err
	}
	gw := strings.TrimSpace(out)
	if net.ParseIP(gw) == nil {
		return "", fmt.Errorf("no valid default gateway found (got %q)", gw)
	}
	return gw, nil
}

// adapterIndex returns the interface index of the named adapter.
func adapterIndex(name string) (string, error) {
	out, err := psOutput(fmt.Sprintf("(Get-NetAdapter -Name '%s').ifIndex", name))
	if err != nil {
		return "", err
	}
	idx := strings.TrimSpace(out)
	if idx == "" {
		return "", fmt.Errorf("adapter %q not found", name)
	}
	return idx, nil
}

func psOutput(script string) (string, error) {
	out, err := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func run(name string, args ...string) error {
	if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s: %s", err, msg)
		}
		return err
	}
	return nil
}
