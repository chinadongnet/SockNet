//go:build windows

package tray

import (
	"fmt"
	"sync"

	"github.com/energye/systray"

	"github.com/chinadong/socknet/internal/engine"
)

// Tray owns the systray message loop (its own goroutine + hidden window) and
// the menu it shows. Menu rows for nodes are rebuilt only when the set of
// instances changes; otherwise their titles are updated in place so an open
// menu doesn't flicker or close under the pointer.
type Tray struct {
	act Actions

	mu      sync.Mutex
	ready   bool // onReady ran: systray calls are safe
	stopped bool
	last    []engine.InstanceStatus // latest status, applied once ready
	rows    []*nodeRow              // current node menu items, in status order
	title   string                  // "SockNet vX.Y.Z"
	tooltip string                  // last tooltip, to skip redundant syscalls
}

type nodeRow struct {
	id    string
	item  *systray.MenuItem
	label string
}

// Start shows the tray icon and returns immediately; the systray event loop
// runs on its own goroutine for the life of the process. icon must be ICO
// bytes (build/windows/icon.ico).
func Start(icon []byte, version string, act Actions) *Tray {
	t := &Tray{act: act, title: "SockNet " + version}
	go systray.Run(func() { t.onReady(icon) }, nil)
	return t
}

func (t *Tray) onReady(icon []byte) {
	if len(icon) > 0 {
		systray.SetIcon(icon)
	}
	systray.SetTooltip(t.title)
	if t.act.ShowWindow != nil {
		systray.SetOnClick(func(systray.IMenu) { t.act.ShowWindow() })
		systray.SetOnDClick(func(systray.IMenu) { t.act.ShowWindow() })
	}
	systray.SetOnRClick(func(m systray.IMenu) { m.ShowMenu() })

	t.mu.Lock()
	t.ready = true
	last := t.last
	t.mu.Unlock()
	t.update(last)
}

func (t *Tray) active() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.stopped
}

func (t *Tray) stop() {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	ready := t.ready
	t.mu.Unlock()
	if ready {
		systray.Quit()
	}
}

func (t *Tray) update(status []engine.InstanceStatus) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last = status
	if !t.ready || t.stopped {
		return
	}

	if !sameNodes(t.rows, status) {
		t.rebuildLocked(status)
	} else {
		for i, st := range status {
			if label := nodeLabel(st); label != t.rows[i].label {
				t.rows[i].label = label
				t.rows[i].item.SetTitle(label)
			}
		}
	}

	running := 0
	for _, st := range status {
		if st.State == "running" {
			running++
		}
	}
	tip := t.title
	if len(status) > 0 {
		tip = fmt.Sprintf("%s — 运行中 %d/%d", t.title, running, len(status))
	}
	if tip != t.tooltip {
		t.tooltip = tip
		systray.SetTooltip(tip)
	}
}

// rebuildLocked recreates the whole menu (systray has no item removal, only a
// full reset). Called with t.mu held, only when the instance set changed.
func (t *Tray) rebuildLocked(status []engine.InstanceStatus) {
	systray.ResetMenu()

	show := systray.AddMenuItem("显示主界面", "打开 SockNet 主窗口")
	if t.act.ShowWindow != nil {
		show.Click(t.act.ShowWindow)
	}
	systray.AddSeparator()

	t.rows = t.rows[:0]
	if len(status) == 0 {
		none := systray.AddMenuItem("暂无节点", "在主界面中添加节点")
		none.Disable()
	}
	for _, st := range status {
		label := nodeLabel(st)
		item := systray.AddMenuItem(label, "点击启动/停止该节点")
		if t.act.Toggle != nil {
			id := st.ID
			item.Click(func() { t.act.Toggle(id) })
		}
		t.rows = append(t.rows, &nodeRow{id: st.ID, item: item, label: label})
	}
	systray.AddSeparator()

	startAll := systray.AddMenuItem("全部启动", "启动所有已启用的节点")
	if t.act.StartAll != nil {
		startAll.Click(t.act.StartAll)
	}
	stopAll := systray.AddMenuItem("全部停止", "停止所有运行中的节点")
	if t.act.StopAll != nil {
		stopAll.Click(t.act.StopAll)
	}
	systray.AddSeparator()

	quit := systray.AddMenuItem("退出", "退出 SockNet")
	if t.act.Quit != nil {
		quit.Click(t.act.Quit)
	}
}

// sameNodes reports whether the menu rows already match the status list
// (same instances, same order), i.e. no structural rebuild is needed.
func sameNodes(rows []*nodeRow, status []engine.InstanceStatus) bool {
	if len(rows) != len(status) {
		return false
	}
	for i, st := range status {
		if rows[i].id != st.ID {
			return false
		}
	}
	return true
}

// nodeLabel renders one menu row: a state glyph, the name, the state in
// Chinese, and the listen address while running.
func nodeLabel(st engine.InstanceStatus) string {
	glyph, text := "○", "已停止"
	switch st.State {
	case "running":
		glyph, text = "●", "运行中"
	case "starting":
		glyph, text = "◐", "启动中"
	case "stopping":
		glyph, text = "◑", "停止中"
	case "error":
		glyph, text = "✕", "错误"
	}
	label := fmt.Sprintf("%s %s — %s", glyph, st.Name, text)
	if st.State == "running" && st.ListenAddr != "" {
		label += " " + st.ListenAddr
	}
	return label
}
