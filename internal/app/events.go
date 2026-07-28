package app

import (
	"context"
	"sync"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/chinadong/socknet/internal/core"
	"github.com/chinadong/socknet/internal/engine"
	"github.com/chinadong/socknet/internal/logging"
)

// Frontend event names.
const (
	evtInstances = "instances:update" // aggregated per-instance status
	evtLog       = "proxy:log"        // live log entries
	evtUpdate    = "update:result"    // release-check result (startup or manual)
)

// eventEmitter forwards backend updates to the Wails runtime. Until the runtime
// context is bound (Startup), emits are no-ops so nothing panics during early
// initialization. It also hooks the log ring's sink to stream logs.
type eventEmitter struct {
	mu  sync.RWMutex
	ctx context.Context
	log *logging.Ring
}

func newEventEmitter(log *logging.Ring) *eventEmitter {
	return &eventEmitter{log: log}
}

// bind wires the runtime context and routes ring-buffer logs to the frontend.
func (e *eventEmitter) bind(ctx context.Context) {
	e.mu.Lock()
	e.ctx = ctx
	e.mu.Unlock()
	e.log.SetSink(func(entry core.LogEntry) {
		e.emit(evtLog, entry)
	})
}

func (e *eventEmitter) emit(name string, data any) {
	e.mu.RLock()
	ctx := e.ctx
	e.mu.RUnlock()
	if ctx == nil {
		return
	}
	wailsruntime.EventsEmit(ctx, name, data)
}

// instances is the Supervisor's aggregated-status callback.
func (e *eventEmitter) instances(status []engine.InstanceStatus) {
	e.emit(evtInstances, status)
}
