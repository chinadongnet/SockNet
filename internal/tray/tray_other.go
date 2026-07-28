//go:build !windows

package tray

import "github.com/chinadong/socknet/internal/engine"

// Tray is inert on non-Windows platforms: no icon is shown and Active() is
// false, so the app keeps the normal close-to-quit behaviour.
type Tray struct{}

// Start returns an inert tray; icon, version and act are ignored.
func Start(icon []byte, version string, act Actions) *Tray { return &Tray{} }

func (t *Tray) update([]engine.InstanceStatus) {}
func (t *Tray) active() bool                   { return false }
func (t *Tray) stop()                          {}
