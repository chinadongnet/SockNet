package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/chinadong/socknet/internal/config"
	"github.com/chinadong/socknet/internal/core"
	"github.com/chinadong/socknet/internal/core/flowlog"
	"github.com/chinadong/socknet/internal/logging"
)

// InstanceStatus is a UI-facing snapshot of one instance.
type InstanceStatus struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Enabled    bool               `json:"enabled"`
	State      string             `json:"state"` // stopped|starting|running|stopping|error
	ListenAddr string             `json:"listenAddr"`
	Error      string             `json:"error,omitempty"`
	Stats      core.StatsSnapshot `json:"stats"`
	TunEnabled bool               `json:"tunEnabled"`
	TunRunning bool               `json:"tunRunning"`
	StartedAt  string             `json:"startedAt,omitempty"`
}

// Supervisor manages one Engine per configured instance and emits an aggregated
// status snapshot on a ticker so the UI can render all instances at once.
type Supervisor struct {
	ring   *logging.Ring
	emit   func([]InstanceStatus)
	detail *flowlog.Recorder // shared per-connection detail log (opt-in)

	mu      sync.Mutex
	order   []string                   // instance IDs in config order
	insts   map[string]config.Instance // last-known instance definitions
	engines map[string]*Engine
	stop    chan struct{}
}

// NewSupervisor creates a supervisor. emit (may be nil) is called ~1/s with the
// current aggregated status.
func NewSupervisor(ring *logging.Ring, emit func([]InstanceStatus)) *Supervisor {
	if ring == nil {
		ring = logging.NewRing(0)
	}
	s := &Supervisor{
		ring:    ring,
		emit:    emit,
		detail:  flowlog.New(),
		insts:   map[string]config.Instance{},
		engines: map[string]*Engine{},
		stop:    make(chan struct{}),
	}
	go s.tick()
	return s
}

// DetailLog returns the shared per-connection detail recorder, which the app
// layer exposes to the UI (enable/disable, read, clear).
func (s *Supervisor) DetailLog() *flowlog.Recorder { return s.detail }

// SetConfig remembers the instance definitions so Status can list them even when
// stopped. It does not start/stop anything.
func (s *Supervisor) SetConfig(cfg config.Config) {
	s.mu.Lock()
	s.order = s.order[:0]
	next := map[string]config.Instance{}
	for _, inst := range cfg.Instances {
		s.order = append(s.order, inst.ID)
		next[inst.ID] = inst
	}
	s.insts = next
	s.mu.Unlock()
	s.notify()
}

// StartInstance starts (or restarts) a single instance by definition.
func (s *Supervisor) StartInstance(inst config.Instance) error {
	s.mu.Lock()
	eng := s.engines[inst.ID]
	if eng == nil || eng.State() == core.StateStopped || eng.State() == core.StateError {
		eng = New(core.NopEvents{}, s.ring.Prefixed("["+displayName(inst)+"] "))
		eng.SetDetailRecorder(s.detail)
		s.engines[inst.ID] = eng
	}
	s.insts[inst.ID] = inst
	if !contains(s.order, inst.ID) {
		s.order = append(s.order, inst.ID)
	}
	s.mu.Unlock()

	err := eng.Start(inst)
	s.notify()
	return err
}

// StopInstance stops a single instance.
func (s *Supervisor) StopInstance(id string) error {
	s.mu.Lock()
	eng := s.engines[id]
	s.mu.Unlock()
	if eng == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	err := eng.Stop(ctx)
	s.notify()
	return err
}

// StartAll validates the config and starts every enabled instance, aggregating
// per-instance failures into one error (best-effort: it starts what it can).
func (s *Supervisor) StartAll(cfg config.Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	s.SetConfig(cfg)
	var errs []string
	for _, inst := range cfg.Instances {
		if !inst.Enabled {
			continue
		}
		// Fill in group member references so the engine can build the upstream.
		resolved, err := cfg.ResolveInstance(inst)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", displayName(inst), err))
			continue
		}
		if err := s.StartInstance(resolved); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", displayName(inst), err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

// StopAll stops every running instance.
func (s *Supervisor) StopAll() error {
	s.mu.Lock()
	ids := make([]string, 0, len(s.engines))
	for id := range s.engines {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		_ = s.StopInstance(id)
	}
	return nil
}

// Status returns the current aggregated status in config order.
func (s *Supervisor) Status() []InstanceStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]InstanceStatus, 0, len(s.order))
	for _, id := range s.order {
		inst := s.insts[id]
		st := InstanceStatus{
			ID:         inst.ID,
			Name:       displayName(inst),
			Enabled:    inst.Enabled,
			State:      core.StateStopped.String(),
			TunEnabled: inst.Tun.Enabled,
		}
		if eng := s.engines[id]; eng != nil {
			st.State = eng.State().String()
			st.ListenAddr = eng.ListenAddr()
			st.Stats = eng.Snapshot()
			st.TunRunning = eng.TunRunning()
			st.Error = eng.LastError()
			if t := eng.StartedAt(); !t.IsZero() {
				st.StartedAt = t.Format(time.RFC3339)
			}
		}
		out = append(out, st)
	}
	return out
}

// RoutePlan returns the TUN route commands for one instance.
func (s *Supervisor) RoutePlan(id string) []string {
	s.mu.Lock()
	eng := s.engines[id]
	s.mu.Unlock()
	if eng == nil {
		return nil
	}
	return eng.TunRoutePlan()
}

// InstanceState returns the state and listen address for one instance (for the
// app's per-instance IP / speed-test helpers).
func (s *Supervisor) InstanceState(id string) (core.State, config.Instance, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	eng := s.engines[id]
	inst, ok := s.insts[id]
	if eng == nil {
		return core.StateStopped, inst, ok
	}
	return eng.State(), inst, ok
}

// Shutdown stops everything and ends the ticker.
func (s *Supervisor) Shutdown() {
	close(s.stop)
	_ = s.StopAll()
}

func (s *Supervisor) tick() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.notify()
		}
	}
}

func (s *Supervisor) notify() {
	if s.emit != nil {
		s.emit(s.Status())
	}
}

func displayName(inst config.Instance) string {
	if inst.Name != "" {
		return inst.Name
	}
	if inst.ID != "" {
		return inst.ID
	}
	return "instance"
}

func contains(ss []string, v string) bool {
	for _, s := range ss {
		if s == v {
			return true
		}
	}
	return false
}
