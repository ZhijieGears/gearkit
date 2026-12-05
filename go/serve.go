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
	"strconv"
	"syscall"
	"time"

	"github.com/ZhijieGears/gearkit/go/datapack"
)

const TimeoutHeader = "Gear-Timeout"

type Gear struct {
	Name     string
	Version  string
	Manifest []byte
	Handler  http.Handler
	Open     func(dataDir string, c Config) (http.Handler, error)
	UI       fs.FS
}

func Mux(g Gear, withUI bool, log *slog.Logger) http.Handler { return mux(g, withUI, nil, log) }

func mux(g Gear, withUI bool, health func() []string, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var problems []string
		if health != nil {
			problems = health()
		}
		if len(problems) == 0 {
			_, _ = io.WriteString(w, `{"status":"ok"}`)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(struct {
			Status   string   `json:"status"`
			Problems []string `json:"problems"`
		}{"failing", problems})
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
		_, _ = fmt.Fprintf(stderr, "usage: gear-%s serve [--socket PATH | --port N] [--ui] [--data DIR] [--models DIR] [--fetch] [--config FILE] | version\n", g.Name)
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
	fetch := fl.Bool("fetch", false, "download the tested version of every published data package, raw file and model the directories lack")
	configFile := fl.String("config", "", "the Gear's config, a JSON object (lazy: units loaded on first use); passed to Open")
	if err := fl.Parse(args[1:]); err != nil {
		return 2
	}
	m, err := datapack.ParseManifest(g.Manifest)
	if err != nil {
		log.Error("manifest", "err", err)
		return 1
	}
	needsData, needsModels := len(m.Data)+len(m.Provided) > 0, len(m.Models) > 0
	switch {
	case (g.Open == nil) == (g.Handler == nil):
		_, _ = fmt.Fprintf(stderr, "gear %s must give exactly one of Open and Handler\n", g.Name)
		return 2
	case needsData && *data == "":
		_, _ = fmt.Fprintf(stderr, "gear %s needs --data DIR\n", g.Name)
		return 2
	case !needsData && *data != "":
		_, _ = fmt.Fprintf(stderr, "gear %s reads no data packages\n", g.Name)
		return 2
	case needsModels && *models == "":
		_, _ = fmt.Fprintf(stderr, "gear %s needs --models DIR\n", g.Name)
		return 2
	case !needsModels && *models != "":
		_, _ = fmt.Fprintf(stderr, "gear %s lists no models\n", g.Name)
		return 2
	case g.Open == nil && *configFile != "":
		_, _ = fmt.Fprintf(stderr, "gear %s takes no config\n", g.Name)
		return 2
	}
	if *fetch && *data == "" && *models == "" {
		_, _ = fmt.Fprintln(stderr, "--fetch needs --data DIR or --models DIR")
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
	config.Models = *models
	var health func() []string
	if *data != "" || *models != "" {
		if *fetch {
			if err := datapack.InstallDirs(*data, *models, g.Manifest); err != nil {
				log.Error("fetch data packages and models", "err", err)
				return 1
			}
		}
		installed, err := datapack.SnapshotDirs(*data, *models, g.Manifest)
		if err != nil {
			log.Error("data packages and models", "err", err)
			return 1
		}
		health = installed.Check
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("serving", "addr", ln.Addr().String(), "ui", *ui)
	if err := Serve(ctx, mux(g, *ui, health, log), ln, 10*time.Second); err != nil {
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
