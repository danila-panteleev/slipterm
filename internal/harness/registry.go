package harness

import (
	"sync"
)

const KimiCodeID = "kimi-code"

type Info struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Available bool   `json:"available"`
}

// Driver describes a pluggable harness runtime.
// Currently only "kimi-code" is registered and implemented (Kimi Code CLI over ACP).
// Future harnesses (e.g. other ACP agents or CLIs) can register an Info here and implement their runtime.
type Driver interface {
	Info() Info
}

type Registry struct {
	mu    sync.RWMutex
	order []string
	infos map[string]Info
}

func NewRegistry() *Registry {
	return &Registry{infos: make(map[string]Info)}
}

func (r *Registry) Register(info Info) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.infos[info.ID]; !exists {
		r.order = append(r.order, info.ID)
	}
	r.infos[info.ID] = info
}

func (r *Registry) Get(id string) (Info, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	info, ok := r.infos[id]
	return info, ok
}

func (r *Registry) List() []Info {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Info, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.infos[id])
	}
	return out
}

var defaultRegistry = func() *Registry {
	r := NewRegistry()
	r.Register(Info{ID: KimiCodeID, Name: "Kimi Code", Available: true})
	return r
}()

func Default() *Registry {
	return defaultRegistry
}
