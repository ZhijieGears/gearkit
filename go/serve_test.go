package gearkit

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func testGear() Gear {
	return Gear{
		Name:     "demo",
		Version:  "v1.2.3",
		Manifest: []byte("name: demo\n"),
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/slow" {
				select {
				case <-r.Context().Done():
					w.WriteHeader(http.StatusGatewayTimeout)
				case <-time.After(2 * time.Second):
					w.WriteHeader(http.StatusOK)
				}
				return
			}
			_, _ = io.WriteString(w, "op:"+r.URL.Path)
		}),
	}
}

func unixClient(socket string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
}

func startUnix(t *testing.T, g Gear, withUI bool) (*http.Client, string, context.CancelFunc, chan error) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "g.sock")
	ln, err := Listen(socket, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	go func() { done <- Serve(ctx, Mux(g, withUI, log), ln, time.Second) }()
	return unixClient(socket), socket, cancel, done
}

func get(t *testing.T, c *http.Client, path string, header map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "http://gear"+path, nil)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestServeRoutes(t *testing.T) {
	c, _, cancel, done := startUnix(t, testGear(), false)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	if code, body := get(t, c, "/healthz", nil); code != 200 || body != `{"status":"ok"}` {
		t.Fatalf("healthz: %d %q", code, body)
	}
	if code, body := get(t, c, "/manifest", nil); code != 200 || body != "name: demo\n" {
		t.Fatalf("manifest: %d %q", code, body)
	}
	if code, body := get(t, c, "/cn-resident-id/check", nil); code != 200 || body != "op:/cn-resident-id/check" {
		t.Fatalf("operation: %d %q", code, body)
	}
	if _, body := get(t, c, "/ui/index.html", nil); body != "op:/ui/index.html" {
		t.Fatalf("UI not enabled: /ui/ must reach the operations handler, got %q", body)
	}
}

func TestTimeoutHeader(t *testing.T) {
	c, _, cancel, done := startUnix(t, testGear(), false)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	start := time.Now()
	if code, _ := get(t, c, "/slow", map[string]string{TimeoutHeader: "50"}); code != http.StatusGatewayTimeout {
		t.Fatalf("slow with budget: status %d", code)
	}
	if time.Since(start) > time.Second {
		t.Fatal("deadline from the timeout header was not applied")
	}
	for _, bad := range []string{"0", "-5", "abc"} {
		code, body := get(t, c, "/x", map[string]string{TimeoutHeader: bad})
		if code != http.StatusBadRequest || !strings.Contains(body, `"code":"gear.invalid_request"`) {
			t.Fatalf("timeout %q: %d %s", bad, code, body)
		}
	}
}

func TestUIServedWhenEnabled(t *testing.T) {
	g := testGear()
	g.UI = fstest.MapFS{"index.html": {Data: []byte("<h1>demo</h1>")}}
	c, _, cancel, done := startUnix(t, g, true)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if code, body := get(t, c, "/ui/index.html", nil); code != 200 || body != "<h1>demo</h1>" {
		t.Fatalf("ui: %d %q", code, body)
	}
}

func TestGracefulShutdownRemovesSocket(t *testing.T) {
	_, socket, cancel, done := startUnix(t, testGear(), false)
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve returned %v", err)
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("socket file still there after shutdown: %v", err)
	}
}

func TestListenStaleAndLiveSocket(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "stale.sock")
	ln, err := net.Listen("unix", stale)
	if err != nil {
		t.Fatal(err)
	}
	ul, ok := ln.(*net.UnixListener)
	if !ok {
		t.Fatalf("listener %T", ln)
	}
	ul.SetUnlinkOnClose(false)
	_ = ln.Close()
	ln2, err := Listen(stale, 0)
	if err != nil {
		t.Fatalf("stale socket not reclaimed: %v", err)
	}
	defer func() { _ = ln2.Close() }()

	if _, err := Listen(stale, 0); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("live socket: want in-use error, got %v", err)
	}
}

func TestMainArguments(t *testing.T) {
	cases := []struct {
		args []string
		code int
		out  string
	}{
		{nil, 2, "usage"},
		{[]string{"version"}, 0, "v1.2.3"},
		{[]string{"nope"}, 2, "unknown command"},
		{[]string{"serve"}, 2, "exactly one"},
		{[]string{"serve", "--socket", "/tmp/x.sock", "--port", "1"}, 2, "exactly one"},
		{[]string{"serve", "--port", "1", "--ui"}, 2, "has no UI"},
		{[]string{"serve", "--port", "1", "--data", "/tmp"}, 2, "reads no data packages"},
	}
	for _, c := range cases {
		var out, errOut bytes.Buffer
		code := Main(testGear(), c.args, &out, &errOut)
		if code != c.code || !strings.Contains(out.String()+errOut.String(), c.out) {
			t.Errorf("%v: code %d, out %q %q", c.args, code, out.String(), errOut.String())
		}
	}
}

func TestMainOpensTheDataDirectory(t *testing.T) {
	g := testGear()
	g.Handler = nil
	got := ""
	g.Open = func(dir string) (http.Handler, error) {
		got = dir
		return nil, errors.New("no packages here")
	}
	var out, errOut bytes.Buffer
	if code := Main(g, []string{"serve", "--port", "1"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "needs --data") {
		t.Fatalf("without --data: %d %q", code, errOut.String())
	}
	dir := t.TempDir()
	out.Reset()
	if code := Main(g, []string{"serve", "--port", "1", "--data", dir}, &out, &errOut); code != 1 || got != dir ||
		!strings.Contains(out.String(), "no packages here") {
		t.Fatalf("with --data: %d %q %q", code, got, out.String())
	}
}
