package gearkit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"sync"
)

// Config is a Gear's configuration: a JSON object in the shape of the manifest's config schema. Every Gear
// reads lazy, the units that load on first use instead of at start-up (launchpad
// docs/platform/performance.md section 2); the rest of the object is the Gear's own.
type Config struct {
	Lazy []string `json:"lazy,omitempty"`
	Raw  json.RawMessage
}

func ParseConfig(b []byte) (Config, error) {
	c := Config{Raw: json.RawMessage(`{}`)}
	if len(bytes.TrimSpace(b)) == 0 {
		return c, nil
	}
	var common struct {
		Lazy []string `json:"lazy"`
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(b, &object); err != nil {
		return c, fmt.Errorf("config: %w", err)
	}
	if err := json.Unmarshal(b, &common); err != nil {
		return c, fmt.Errorf("config: %w", err)
	}
	for _, p := range common.Lazy {
		if _, err := path.Match(p, ""); err != nil {
			return c, fmt.Errorf("config: lazy pattern %q: %w", p, err)
		}
	}
	c.Lazy, c.Raw = common.Lazy, slices.Clone(json.RawMessage(b))
	return c, nil
}

func (c Config) IsLazy(unit string) bool {
	for _, p := range c.Lazy {
		if ok, _ := path.Match(p, unit); ok {
			return true
		}
	}
	return false
}

// LoadModes are the two times units load; tests run in both (launchpad docs/platform/performance.md
// section 2).
func LoadModes() map[string]Config {
	return map[string]Config{"eager": {}, "lazy": {Lazy: []string{"*"}}}
}

// Units are the load units of launchpad docs/platform/performance.md section 2 that a Gear builds from code
// or data: each loads once, at Start unless the config makes it lazy, else on its first call.
type Units struct {
	config  Config
	loaders map[string]func() error
}

func NewUnits(c Config) *Units { return &Units{config: c, loaders: map[string]func() error{}} }

func Unit[T any](u *Units, name string, load func() (T, error)) func() (T, error) {
	once := sync.OnceValues(load)
	u.loaders[name] = func() error { _, err := once(); return err }
	return once
}

func (u *Units) Start() error {
	for _, name := range slices.Sorted(maps.Keys(u.loaders)) {
		if u.config.IsLazy(name) {
			continue
		}
		if err := u.loaders[name](); err != nil {
			return fmt.Errorf("unit %s: %w", name, err)
		}
	}
	return nil
}
