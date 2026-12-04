// Package gearkit is the shared runtime of Go Gears: the standalone entry point
// (serve on a Unix socket or a TCP port), health check, manifest, per-request
// timeout and graceful shutdown. A Gear supplies its generated HTTP handler and
// its manifest; everything a Gear does not own lives here so that every Gear
// repository stays small and behaves the same.
package gearkit

import (
	"context"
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
	"strconv"
	"syscall"
	"time"
)

// TimeoutHeader carries the caller's remaining time budget in milliseconds.
// The request context gets this deadline, so work and calls to other Gears
// stop when the caller has given up.
const TimeoutHeader = "Gear-Timeout"

// Gear describes one Gear to serve.
type Gear struct {
	Name     string       // the Gear's name, as in its manifest
	Version  string       // release version; set by the build
	Manifest []byte       // the content of gear.yaml, served at /manifest
	Handler  http.Handler // the contract's operations (generated server)
	UI       fs.FS        // optional standalone UI; nil when the Gear has none
}

// Mux returns the full HTTP handler of a Gear: /healthz, /manifest, the UI
// under /ui/ when enabled, and the contract's operations for everything else.
func Mux(g Gear, withUI bool, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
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
			WriteProblem(w, Problem{Status: http.StatusBadRequest, Code: CodeInvalidRequest,
				Detail: TimeoutHeader + " must be a positive number of milliseconds"})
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

// Listen opens a Unix socket (when socket is set) or a TCP port. A socket
// file left behind by a process that is gone is removed; one that still
// answers is an error, so two copies never share a socket.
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

// Serve serves g on ln until ctx is done, then shuts down gracefully,
// letting requests in flight finish for up to grace.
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

// Main is the standalone entry point of a Gear's executable:
//
//	gear-<name> serve [--socket PATH | --port N] [--ui]
//	gear-<name> version
//
// It returns the process exit code.
func Main(g Gear, args []string, stdout, stderr io.Writer) int {
	log := slog.New(slog.NewJSONHandler(stdout, nil)).With("gear", g.Name, "version", g.Version)
	slog.SetDefault(log)
	if len(args) == 0 {
		fmt.Fprintf(stderr, "usage: gear-%s serve [--socket PATH | --port N] [--ui] | version\n", g.Name)
		return 2
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(stdout, g.Version)
		return 0
	case "serve":
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", args[0])
		return 2
	}
	fl := flag.NewFlagSet("serve", flag.ContinueOnError)
	fl.SetOutput(stderr)
	socket := fl.String("socket", "", "listen on this Unix socket")
	port := fl.Int("port", 0, "listen on this TCP port")
	ui := fl.Bool("ui", false, "serve the standalone UI under /ui/")
	if err := fl.Parse(args[1:]); err != nil {
		return 2
	}
	if (*socket == "") == (*port == 0) {
		fmt.Fprintln(stderr, "give exactly one of --socket or --port")
		return 2
	}
	if *ui && g.UI == nil {
		fmt.Fprintf(stderr, "gear %s has no UI\n", g.Name)
		return 2
	}
	ln, err := Listen(*socket, *port)
	if err != nil {
		log.Error("listen", "err", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("serving", "addr", ln.Addr().String(), "ui", *ui)
	if err := Serve(ctx, Mux(g, *ui, log), ln, 10*time.Second); err != nil {
		log.Error("serve", "err", err)
		return 1
	}
	log.Info("stopped")
	return 0
}
