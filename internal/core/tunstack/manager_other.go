//go:build !windows

package tunstack

import (
	"errors"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
)

// Manager is a no-op on non-Windows platforms in this build.
type Manager struct{}

func New(_ Logger) *Manager { return &Manager{} }

func (m *Manager) Start(_ core.Upstream, _ config.TunConfig, _ []string) error {
	return errors.New("TUN (virtual NIC) mode is only supported on Windows in this build")
}

func (m *Manager) Stop() error       { return nil }
func (m *Manager) Running() bool      { return false }
func (m *Manager) RoutePlan() []string { return nil }

// Supported reports whether TUN mode can run on this platform/build.
func Supported() bool { return false }

// IsAdmin reports whether the process has the privileges TUN mode needs.
func IsAdmin() bool { return false }
