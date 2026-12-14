package gearkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"sync"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

// Config is a Gear's configuration: a JSON object in the shape of the manifest's config schema. Every Gear
// reads lazy, the units that load on first use instead of at start-up (launchpad
// docs/platform/performance.md section 2), and needs, the configs of the Gears it calls by name (Need); the rest
// of the object is the Gear's own. Models, Database and Needs are not in the object: Models is the directory of the
// manifest's models, Database the PostgreSQL URL of the Gear's own role (it holds a password: never log it), Needs
// where each Gear of the needs chain has its data, models and database. serve sets them from --models, --need-data,
// --need-models and the environment (Gear.Databases), launchpad to setup's .gears/models/<Gear> and
// .gears/data/<Gear> and to its own database (launchpad docs/platform/gears.md section 3.3).
type Config struct {
	Lazy        []string `json:"lazy,omitempty"`
	Raw         json.RawMessage
	Models      string            `json:"-"`
	Database    string            `json:"-"`
	Needs       map[string]Needed `json:"-"`
	needConfigs map[string]json.RawMessage
}

type Needed struct {
	Data, Models, Database string
}

func ParseConfig(b []byte) (Config, error) {
	c := Config{Raw: json.RawMessage(`{}`)}
	if len(bytes.TrimSpace(b)) == 0 {
		return c, nil
	}
	var common struct {
		Lazy  []string                   `json:"lazy"`
		Needs map[string]json.RawMessage `json:"needs"`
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
	for _, g := range slices.Sorted(maps.Keys(common.Needs)) {
		n, err := ParseConfig(common.Needs[g])
		if err != nil {
			return c, fmt.Errorf("config of needed Gear %s: %w", g, err)
		}
		if n.needConfigs != nil {
			return c, fmt.Errorf("config of needed Gear %s: the configs of the whole needs chain sit in the top config's needs", g)
		}
	}
	c.Lazy, c.Raw, c.needConfigs = common.Lazy, slices.Clone(json.RawMessage(b)), common.Needs
	return c, nil
}

func (c Config) Need(gear string) (string, Config, error) {
	where, ok := c.Needs[gear]
	if !ok {
		return "", Config{}, fmt.Errorf("config: no directories for needed Gear %s (serve --need-data, launchpad .gears/data/%s)", gear, gear)
	}
	n, err := ParseConfig(c.needConfigs[gear])
	if err != nil {
		return "", Config{}, err
	}
	n.Models, n.Database, n.Needs, n.needConfigs = where.Models, where.Database, c.Needs, c.needConfigs
	return where.Data, n, nil
}

func (c Config) IsLazy(unit string) bool {
	for _, p := range c.Lazy {
		if ok, _ := path.Match(p, unit); ok {
			return true
		}
	}
	return false
}

// LoadModes are the two times units load (launchpad docs/platform/performance.md section 2): tests run every case
// eagerly and check each unit's first use lazily; bench/load measures both.
func LoadModes() map[string]Config {
	return map[string]Config{"eager": {}, "lazy": {Lazy: []string{"*"}}}
}

// Units are the load units of launchpad docs/platform/performance.md section 2: the data packages and files
// (Data) and what a Gear builds from code or data (Unit). Each loads once, at start-up unless the config makes
// it lazy, else on its first use. A Unit named like a package builds that package's derived index.
type Units struct {
	config  Config
	loaders map[string]func() error
	data    *datapack.Set
}

func NewUnits(c Config) *Units { return &Units{config: c, loaders: map[string]func() error{}} }

func Unit[T any](u *Units, name string, load func() (T, error)) func() (T, error) {
	if _, ok := u.loaders[name]; ok {
		panic(fmt.Sprintf("gearkit: unit %s registered twice", name))
	}
	once := sync.OnceValues(load)
	u.loaders[name] = func() error { _, err := once(); return err }
	return once
}

func (u *Units) Data(dir string, manifest []byte) (*datapack.Set, error) {
	if u.data != nil {
		return nil, errors.New("gearkit: Units.Data called twice")
	}
	s, err := datapack.LoadDirs(dir, u.config.Models, manifest, u.config.IsLazy)
	if err != nil {
		return nil, err
	}
	u.data = s
	return s, nil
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

func (u *Units) Names() []string {
	names := slices.Collect(maps.Keys(u.loaders))
	if u.data != nil {
		names = append(names, u.data.Installed("")...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func (u *Units) Load(name string) error {
	if load, ok := u.loaders[name]; ok {
		return load()
	}
	if u.data != nil && slices.Contains(u.data.Installed(""), name) {
		return u.data.Open(name)
	}
	return fmt.Errorf("no unit %s", name)
}
