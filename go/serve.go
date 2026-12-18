package gearkit

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ZhijieGears/gearkit/go/datapack"
	"github.com/ZhijieGears/gearkit/go/internal/stuck"
)

const (
	TimeoutHeader = "Gear-Timeout"
	healthTimeout = 5 * time.Second
)

type Gear struct {
	Name     string
	Version  string
	Manifest []byte
	// Needs are the manifests of every Gear of the needs chain (gear.yaml needs, launchpad docs/platform/gears.md
	// section 2.2), by name: serve installs, checks and places their data and models like this Gear's.
	Needs map[string][]byte
	// Databases are the stored data of the Gears of the chain whose manifest declares database, this one included,
	// by name: database.For(Migrations). serve takes the URLs from the environment, since a list of processes shows
	// flags: GEAR_DATABASE_URL for the Gear's own role, GEAR_DATABASE_URL_MIGRATE for the owner of the tables if that
	// is another one; for a needed Gear GEAR_NEED_DATABASE_URL_<NAME> and GEAR_NEED_DATABASE_URL_MIGRATE_<NAME>
	// (launchpad gears/README.md section 2.2).
	Databases map[string]Database
	Handler   http.Handler
	Open      func(dataDir string, c Config) (http.Handler, error)
	UI        fs.FS
}

type Database interface {
	Prepare(ctx context.Context, gear string, m datapack.Database, migrateURL, url string) error
	Check(ctx context.Context, url string) error
}

func Mux(g Gear, withUI bool, log *slog.Logger) http.Handler { return mux(g, withUI, nil, log) }

type health func(ctx context.Context) (problems, stale []string)

func mux(g Gear, withUI bool, check health, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var problems, stale []string
		if check != nil {
			problems, stale = check(r.Context())
		}
		problems = append(problems, stuck.Problems()...)
		status := "ok"
		if len(problems) > 0 {
			status = "failing"
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(struct {
			Status   string   `json:"status"`
			Problems []string `json:"problems,omitempty"`
			Stale    []string `json:"stale,omitempty"`
		}{status, problems, stale})
	})
	mux.HandleFunc("GET /manifest", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/yaml")
		_, _ = w.Write(g.Manifest)
	})
	if withUI {
		mux.Handle("GET /ui/", http.StripPrefix("/ui/", http.FileServerFS(g.UI)))
	}
	mux.Handle("/", withTimeout(g.Handler))
	return logRequests(mux, log)
}

func withTimeout(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := r.Header.Get(TimeoutHeader)
		if v == "" {
			next.ServeHTTP(w, r)
			return
		}
		ms, err := strconv.ParseInt(v, 10, 64)
		if err != nil || ms <= 0 {
			WriteProblem(w, Problem{
				Status: http.StatusBadRequest, Code: CodeInvalidRequest,
				Detail: TimeoutHeader + " must be a positive number of milliseconds",
			})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Duration(ms)*time.Millisecond)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func logRequests(next http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		log.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"duration_ms", float64(time.Since(start).Microseconds())/1000)
	})
}

func Listen(socket string, port int) (net.Listener, error) {
	if socket == "" {
		return net.Listen("tcp", fmt.Sprintf(":%d", port))
	}
	ln, err := net.Listen("unix", socket)
	if err == nil || !errors.Is(err, syscall.EADDRINUSE) {
		return ln, err
	}
	if c, dialErr := net.Dial("unix", socket); dialErr == nil {
		_ = c.Close()
		return nil, fmt.Errorf("socket %s is in use by a running process", socket)
	}
	if rmErr := os.Remove(socket); rmErr != nil {
		return nil, fmt.Errorf("remove stale socket %s: %w", socket, rmErr)
	}
	return net.Listen("unix", socket)
}

func Serve(ctx context.Context, h http.Handler, ln net.Listener, grace time.Duration) error {
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func Main(g Gear, args []string, stdout, stderr io.Writer) int {
	log := slog.New(slog.NewJSONHandler(stdout, nil)).With("gear", g.Name, "version", g.Version)
	slog.SetDefault(log)
	if len(args) == 0 {
		_, _ = fmt.Fprintf(stderr, "usage: gear-%s serve [--socket PATH | --port N] [--ui] [--data DIR] [--models DIR] [--need-data GEAR=DIR]... [--need-models GEAR=DIR]... [--fetch] [--config FILE] | version\na Gear with stored data finds its PostgreSQL in the environment: GEAR_DATABASE_URL, and GEAR_DATABASE_URL_MIGRATE if another role owns the tables\n", g.Name)
		return 2
	}
	switch args[0] {
	case "version":
		_, _ = fmt.Fprintln(stdout, g.Version)
		return 0
	case "serve":
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n", args[0])
		return 2
	}
	fl := flag.NewFlagSet("serve", flag.ContinueOnError)
	fl.SetOutput(stderr)
	socket := fl.String("socket", "", "listen on this Unix socket")
	port := fl.Int("port", 0, "listen on this TCP port")
	ui := fl.Bool("ui", false, "serve the standalone UI under /ui/")
	data := fl.String("data", "", "directory of the data packages, <name>.gpk")
	models := fl.String("models", "", "directory of the models the manifest lists")
	needData, needModels := map[string]string{}, map[string]string{}
	fl.Func("need-data", "GEAR=DIR: the data directory of a Gear of the needs chain (repeat for each)", gearDir(needData))
	fl.Func("need-models", "GEAR=DIR: the models directory of a Gear of the needs chain (repeat for each)", gearDir(needModels))
	fetch := fl.Bool("fetch", false, "download the tested version of every published data package, raw file and model the directories lack")
	configFile := fl.String("config", "", "the Gear's config, a JSON object (lazy: units loaded on first use; needs: the configs of needed Gears); passed to Open")
	if err := fl.Parse(args[1:]); err != nil {
		return 2
	}
	gears, err := placeChain(g, *data, *models, needData, needModels)
	if err != nil {
		log.Error("manifest", "err", err)
		return 1
	}
	if err := placeDatabases(gears, g.Databases, os.Getenv); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 2
	}
	anyDir := false
	for _, p := range gears {
		if msg := p.check(); msg != "" {
			_, _ = fmt.Fprintln(stderr, msg)
			return 2
		}
		anyDir = anyDir || p.data != "" || p.models != ""
	}
	switch {
	case (g.Open == nil) == (g.Handler == nil):
		_, _ = fmt.Fprintf(stderr, "gear %s must give exactly one of Open and Handler\n", g.Name)
		return 2
	case g.Open == nil && *configFile != "":
		_, _ = fmt.Fprintf(stderr, "gear %s takes no config\n", g.Name)
		return 2
	case *fetch && !anyDir:
		_, _ = fmt.Fprintln(stderr, "--fetch needs a data or models directory")
		return 2
	}
	if (*socket == "") == (*port == 0) {
		_, _ = fmt.Fprintln(stderr, "give exactly one of --socket or --port")
		return 2
	}
	if *ui && g.UI == nil {
		_, _ = fmt.Fprintf(stderr, "gear %s has no UI\n", g.Name)
		return 2
	}
	config := Config{Raw: []byte("{}")}
	if *configFile != "" {
		b, err := readFile(*configFile)
		if err == nil {
			config, err = ParseConfig(b)
		}
		if err != nil {
			log.Error("read config", "err", err)
			return 1
		}
	}
	config.Models, config.Database = *models, gears[0].databaseURL
	for _, p := range gears[1:] {
		if config.Needs == nil {
			config.Needs = map[string]Needed{}
		}
		config.Needs[p.name] = Needed{Data: p.data, Models: p.models, Database: p.databaseURL}
	}
	check, err := watch(gears, *fetch, time.Now)
	if err != nil {
		log.Error("data packages and models", "err", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for _, p := range gears {
		if p.database == nil {
			continue
		}
		if err := p.database.Prepare(ctx, p.name, *p.m.Database, p.migrateURL, p.databaseURL); err != nil {
			log.Error("database", "of", p.name, "err", err)
			return 1
		}
	}
	if g.Open != nil {
		h, err := g.Open(*data, config)
		if err != nil {
			log.Error("open", "err", err)
			return 1
		}
		g.Handler = h
	}
	ln, err := Listen(*socket, *port)
	if err != nil {
		log.Error("listen", "err", err)
		return 1
	}
	log.Info("serving", "addr", ln.Addr().String(), "ui", *ui)
	if err := Serve(ctx, mux(g, *ui, check, log), ln, 10*time.Second); err != nil {
		log.Error("serve", "err", err)
		return 1
	}
	log.Info("stopped")
	return 0
}

func readFile(name string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(name))
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.ReadFile(filepath.Base(name))
}

type placed struct {
	name, data, models string
	manifest           []byte
	m                  datapack.Manifest
	dataFlag           string
	modelsFlag         string

	database                Database
	databaseURL, migrateURL string
}

func placeChain(g Gear, data, models string, needData, needModels map[string]string) ([]placed, error) {
	m, err := datapack.ParseManifest(g.Manifest)
	if err != nil {
		return nil, err
	}
	out := []placed{{name: g.Name, data: data, models: models, manifest: g.Manifest, m: m, dataFlag: "--data DIR", modelsFlag: "--models DIR"}}
	seen := map[string]bool{g.Name: true}
	for i := 0; i < len(out); i++ {
		for _, n := range out[i].m.Needs {
			if seen[n.Gear] {
				continue
			}
			seen[n.Gear] = true
			b, ok := g.Needs[n.Gear]
			if !ok {
				return nil, fmt.Errorf("gear %s needs %s: give its manifest in Gear.Needs", out[i].name, n.Gear)
			}
			nm, err := datapack.ParseManifest(b)
			if err != nil {
				return nil, fmt.Errorf("gear %s: %w", n.Gear, err)
			}
			out = append(out, placed{
				name: n.Gear, data: needData[n.Gear], models: needModels[n.Gear], manifest: b, m: nm,
				dataFlag: "--need-data " + n.Gear + "=DIR", modelsFlag: "--need-models " + n.Gear + "=DIR",
			})
		}
	}
	for name := range g.Needs {
		if !seen[name] {
			return nil, fmt.Errorf("Gear.Needs gives %s, which no Gear of the chain needs", name)
		}
	}
	for _, dirs := range []map[string]string{needData, needModels} {
		for name := range dirs {
			if !seen[name] || name == g.Name {
				return nil, fmt.Errorf("%s is not a Gear of the needs chain", name)
			}
		}
	}
	return out, nil
}

func placeDatabases(gears []placed, databases map[string]Database, getenv func(string) string) error {
	for name := range databases {
		if !slices.ContainsFunc(gears, func(p placed) bool { return p.name == name && p.m.Database != nil }) {
			return fmt.Errorf("Gear.Databases gives %s, which is no Gear of the chain that declares a database", name)
		}
	}
	for i := range gears {
		p := &gears[i]
		if p.m.Database == nil {
			continue
		}
		if p.database = databases[p.name]; p.database == nil {
			return fmt.Errorf("gear %s declares a database: give its migrations in Gear.Databases", p.name)
		}
		app, migrate := "GEAR_DATABASE_URL", "GEAR_DATABASE_URL_MIGRATE"
		if i > 0 {
			upper := strings.ToUpper(strings.ReplaceAll(p.name, "-", "_"))
			app, migrate = "GEAR_NEED_DATABASE_URL_"+upper, "GEAR_NEED_DATABASE_URL_MIGRATE_"+upper
		}
		p.databaseURL, p.migrateURL = getenv(app), getenv(migrate)
		if p.databaseURL == "" {
			return fmt.Errorf("gear %s stores data: set %s in the environment to the PostgreSQL URL of its role", p.name, app)
		}
		if p.migrateURL == "" {
			p.migrateURL = p.databaseURL
		}
	}
	return nil
}

func (p placed) check() string {
	hasData, hasModels := len(p.m.Data)+len(p.m.Provided) > 0, len(p.m.Models) > 0
	switch {
	case hasData && p.data == "":
		return fmt.Sprintf("gear %s needs %s", p.name, p.dataFlag)
	case !hasData && p.data != "":
		return fmt.Sprintf("gear %s reads no data packages", p.name)
	case hasModels && p.models == "":
		return fmt.Sprintf("gear %s needs %s", p.name, p.modelsFlag)
	case !hasModels && p.models != "":
		return fmt.Sprintf("gear %s lists no models", p.name)
	}
	return ""
}

func gearDir(dirs map[string]string) func(string) error {
	return func(v string) error {
		name, dir, ok := strings.Cut(v, "=")
		switch {
		case !ok || name == "" || dir == "":
			return errors.New("want GEAR=DIR")
		case dirs[name] != "":
			return fmt.Errorf("%s given twice", name)
		}
		dirs[name] = dir
		return nil
	}
}

func prefixed(prefix string, lines []string) []string {
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return lines
}

func watch(gears []placed, fetch bool, now func() time.Time) (health, error) {
	var checks []health
	for _, p := range gears {
		prefix := ""
		if p.name != gears[0].name {
			prefix = p.name + "/"
		}
		if p.database != nil {
			checks = append(checks, func(ctx context.Context) (problems, stale []string) {
				ctx, cancel := context.WithTimeout(ctx, healthTimeout)
				defer cancel()
				if err := p.database.Check(ctx, p.databaseURL); err != nil {
					problems = []string{prefix + "database: " + err.Error()}
				}
				return problems, nil
			})
		}
		if p.data == "" && p.models == "" {
			continue
		}
		if fetch {
			if err := datapack.InstallDirs(p.data, p.models, p.manifest); err != nil {
				return nil, fmt.Errorf("fetch %s: %w", p.name, err)
			}
		}
		installed, err := datapack.SnapshotDirs(p.data, p.models, p.manifest)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.name, err)
		}
		checks = append(checks, func(context.Context) (problems, stale []string) {
			return prefixed(prefix, installed.Check()), prefixed(prefix, installed.Stale(now()))
		})
	}
	if len(checks) == 0 {
		return nil, nil
	}
	return func(ctx context.Context) (problems, stale []string) {
		for _, c := range checks {
			p, s := c(ctx)
			problems, stale = append(problems, p...), append(stale, s...)
		}
		return problems, stale
	}, nil
}
