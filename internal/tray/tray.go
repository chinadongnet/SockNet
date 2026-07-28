// Package tray puts SockNet in the system notification area: the window's
// close button hides to the tray, and the tray menu mirrors each instance's
// live state so nodes can be started/stopped without opening the window.
//
// Only Windows has an implementation (the platform SockNet's virtual NIC
// targets); elsewhere Start returns an inert Tray whose Active() is false,
// which makes the app fall back to the normal close-to-quit behaviour.
package tray

import "github.com/chinadong/socknet/internal/engine"

// Actions are the callbacks the tray menu invokes on the app layer. Any nil
// callback renders its menu entry inert.
type Actions struct {
	ShowWindow func()          // "显示主界面" and icon click
	Quit       func()          // "退出" — must actually terminate the app
	StartAll   func()          // "全部启动"
	StopAll    func()          // "全部停止"
	Toggle     func(id string) // click on a node row: start if stopped, stop if running
}

// Update receives the supervisor's aggregated per-instance status (~1/s) and
// refreshes the menu rows and the icon tooltip.
func (t *Tray) Update(status []engine.InstanceStatus) { t.update(status) }

// Active reports whether a tray icon is (or is being) shown. When false the
// app must not intercept window close, or the user could not exit at all.
func (t *Tray) Active() bool { return t.active() }

// Stop removes the tray icon. Safe to call on an inactive tray.
func (t *Tray) Stop() { t.stop() }
