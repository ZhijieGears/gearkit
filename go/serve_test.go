package gearkit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ZhijieGears/gearkit/go/datapack"
	"github.com/ZhijieGears/gearkit/go/internal/stuck"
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

	if code, body := get(t, c, "/healthz", nil); code != 200 || body != "{\"status\":\"ok\"}\n" {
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
	g.Manifest = []byte("name: demo\ndata:\n  - {name: tz, format: 1, version: '1', release: https://x/tz.gpk, size: 1, sha256: ab}\n")
	got, lazy := "", []string(nil)
	g.Open = func(dir string, c Config) (http.Handler, error) {
		got, lazy = dir, c.Lazy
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
	config := filepath.Join(dir, "config.json")
	for body, code := range map[string]int{`{"lazy":["tzdb","entityforms-*"]}`: 1, `{"lazy":["["]}`: 1, `[1]`: 1} {
		if err := os.WriteFile(config, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		lazy = nil
		c := Main(g, []string{"serve", "--port", "1", "--data", dir, "--config", config}, &out, &errOut)
		opened := strings.Contains(out.String(), "no packages here")
		if c != code || opened != (body == `{"lazy":["tzdb","entityforms-*"]}`) || opened && len(lazy) != 2 {
			t.Errorf("config %s: %d %v %q", body, c, lazy, out.String())
		}
	}
}

func TestMainGivesTheConfigWithoutData(t *testing.T) {
	g := testGear()
	g.Handler = nil
	got, lazy := "unset", []string(nil)
	g.Open = func(dir string, c Config) (http.Handler, error) {
		got, lazy = dir, c.Lazy
		return nil, errors.New("opened")
	}
	config := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(config, []byte(`{"lazy":["qr"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := Main(g, []string{"serve", "--port", "1", "--config", config}, &out, &errOut); code != 1 || got != "" || len(lazy) != 1 {
		t.Fatalf("a Gear without data: %d %q %v %q", code, got, lazy, errOut.String())
	}
	if code := Main(testGear(), []string{"serve", "--port", "1", "--config", config}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "takes no config") {
		t.Fatalf("a Handler Gear given a config: %d %q", code, errOut.String())
	}
}

func TestHealthReportsChangedDataFilesAndStalePackages(t *testing.T) {
	own, needed := t.TempDir(), t.TempDir()
	for name, body := range map[string]string{own + "/tz.gpk": "12345", own + "/zx.wasm": "abc", needed + "/holidays.gpk": "1"} {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	g := testGear()
	g.Manifest = []byte("data:\n  - {name: tz, format: 1, version: \"2026.01.05\", updates: P1M}\n  - {name: zx, file: zx.wasm}\n  - {name: other, format: 1}\nneeds:\n  - {gear: calendar, major: 1}\n")
	g.Needs = map[string][]byte{"calendar": []byte("data:\n  - {name: holidays, format: 1, version: \"2026.01.05\", updates: P1Y}\n")}
	gears, err := placeChain(g, own, "", map[string]string{"calendar": needed}, nil)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	check, err := watch(gears, false, func() time.Time { return day })
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(mux(g, false, check, slog.New(slog.NewJSONHandler(io.Discard, nil))))
	defer s.Close()
	health := func() (int, string) {
		resp, err := http.Get(s.URL + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
	if code, body := health(); code != 200 || body != `{"status":"ok","stale":["tz: version 2026.01.05, the source publishes every P1M"]}` {
		t.Fatalf("installed as at start, tz a month old: %d %s", code, body)
	}
	day = time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	if err := os.WriteFile(filepath.Join(own, "tz.gpk"), []byte("1234"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(own, "zx.wasm")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(needed, "holidays.gpk")); err != nil {
		t.Fatal(err)
	}
	want := `{"status":"failing","problems":["tz.gpk: 4 bytes, 5 when the Gear started","zx.wasm: missing","calendar/holidays.gpk: missing"],` +
		`"stale":["tz: version 2026.01.05, the source publishes every P1M","calendar/holidays: version 2026.01.05, the source publishes every P1Y"]}`
	if code, body := health(); code != 503 || body != want {
		t.Fatalf("changed and deleted: %d %s", code, body)
	}
	if check, err := watch(gears[:1], false, time.Now); err != nil || check == nil {
		t.Fatalf("own data only: %v", err)
	}
	if check, err := watch([]placed{{name: "plain"}}, false, time.Now); err != nil || check != nil {
		t.Fatalf("no directories: %v", err)
	}
}

func TestUnits(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "zx.wasm"), []byte("wasm"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := []byte("data:\n  - {name: zx, file: zx.wasm, size: 4}\n  - {name: absent, file: absent.wasm}\n")
	for mode, c := range LoadModes() {
		u := NewUnits(c)
		s, err := u.Data(dir, manifest)
		if err != nil {
			t.Fatal(err)
		}
		built := 0
		Unit(u, "index", func() (int, error) { built++; return 1, nil })
		if err := u.Start(); err != nil {
			t.Fatal(err)
		}
		if got := u.Names(); !slices.Equal(got, []string{"index", "zx"}) {
			t.Errorf("%s: names %v", mode, got)
		}
		if err := u.Load("index"); err != nil || built != 1 {
			t.Errorf("%s: load index: %v, built %d", mode, err, built)
		}
		if err := u.Load("zx"); err != nil {
			t.Errorf("%s: load zx: %v", mode, err)
		}
		if b, err := s.File("zx"); err != nil || string(b) != "wasm" {
			t.Errorf("%s: file zx: %q %v", mode, b, err)
		}
		if _, err := s.File("absent"); !errors.Is(err, datapack.ErrMissing) {
			t.Errorf("%s: absent file: %v", mode, err)
		}
		if err := u.Load("absent"); err == nil {
			t.Errorf("%s: a unit not installed loaded", mode)
		}
		_ = s.Close()
	}
	defer func() {
		if recover() == nil {
			t.Error("a unit registered twice")
		}
	}()
	u := NewUnits(Config{})
	Unit(u, "a", func() (int, error) { return 1, nil })
	Unit(u, "a", func() (int, error) { return 1, nil })
}

func TestUnitsLoadModelsFromTheConfiguredDirectory(t *testing.T) {
	data, models := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(models, "m.onnx"), []byte("weights"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := []byte("models:\n  - {name: m, file: m.onnx, size: 7}\n")
	for mode, c := range LoadModes() {
		c.Models = models
		u := NewUnits(c)
		s, err := u.Data(data, manifest)
		if err != nil {
			t.Fatal(err)
		}
		if got := u.Names(); !slices.Equal(got, []string{"m"}) {
			t.Errorf("%s: names %v", mode, got)
		}
		if b, err := s.File("m"); err != nil || string(b) != "weights" {
			t.Errorf("%s: model: %q %v", mode, b, err)
		}
		_ = s.Close()
	}
	s, err := NewUnits(Config{}).Data(data, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.File("m"); !errors.Is(err, datapack.ErrMissing) {
		t.Errorf("without a models directory: %v", err)
	}
}

func TestMainGivesTheModelsDirectory(t *testing.T) {
	g := testGear()
	g.Handler = nil
	g.Manifest = []byte("name: demo\nmodels:\n  - {name: m, file: m.onnx, version: '1', release: https://x/m.onnx, size: 1, sha256: ab}\n")
	data, models := "unset", "unset"
	g.Open = func(dir string, c Config) (http.Handler, error) {
		data, models = dir, c.Models
		return nil, errors.New("opened")
	}
	var out, errOut bytes.Buffer
	if code := Main(g, []string{"serve", "--port", "1"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "needs --models") {
		t.Fatalf("without --models: %d %q", code, errOut.String())
	}
	dir := t.TempDir()
	if code := Main(g, []string{"serve", "--port", "1", "--models", dir}, &out, &errOut); code != 1 || data != "" || models != dir {
		t.Fatalf("with --models: %d data %q models %q %q", code, data, models, errOut.String())
	}
	if code := Main(testGear(), []string{"serve", "--port", "1", "--models", dir}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "lists no models") {
		t.Fatalf("a Gear without models given --models: %d %q", code, errOut.String())
	}
}

func TestConfig(t *testing.T) {
	c, err := ParseConfig([]byte(`{"lazy":["entityforms-lang-*"],"own":1}`))
	if err != nil || !c.IsLazy("entityforms-lang-de") || c.IsLazy("entityforms-country-DE") || string(c.Raw) != `{"lazy":["entityforms-lang-*"],"own":1}` {
		t.Fatalf("%+v %v", c, err)
	}
	if c, err := ParseConfig(nil); err != nil || c.IsLazy("x") || string(c.Raw) != "{}" {
		t.Fatalf("empty: %+v %v", c, err)
	}
	u := NewUnits(Config{Lazy: []string{"late"}})
	var loaded []string
	early := Unit(u, "early", func() (int, error) { loaded = append(loaded, "early"); return 1, nil })
	late := Unit(u, "late", func() (int, error) { loaded = append(loaded, "late"); return 2, nil })
	if err := u.Start(); err != nil || strings.Join(loaded, ",") != "early" {
		t.Fatalf("start: %v %v", loaded, err)
	}
	if v, _ := late(); v != 2 || strings.Join(loaded, ",") != "early,late" {
		t.Fatalf("first use: %v", loaded)
	}
	if v, _ := early(); v != 1 || len(loaded) != 2 {
		t.Fatalf("loaded twice: %v", loaded)
	}
	failing := NewUnits(Config{})
	Unit(failing, "broken", func() (int, error) { return 0, errors.New("damaged") })
	if err := failing.Start(); err == nil || !strings.Contains(err.Error(), "unit broken: damaged") {
		t.Fatalf("a failing unit: %v", err)
	}
}

func TestMainPlacesTheNeedsChain(t *testing.T) {
	g := testGear()
	g.Handler = nil
	g.Manifest = []byte("name: address\nneeds:\n  - {gear: identifier, major: 3}\n")
	g.Needs = map[string][]byte{
		"identifier": []byte("data:\n  - {name: phones, format: 1, version: '1', release: https://x/p.gpk, size: 1, sha256: ab}\nneeds:\n  - {gear: langid, major: 1}\n"),
		"langid":     []byte("models:\n  - {name: m, file: m.onnx, version: '1', release: https://x/m.onnx, size: 1, sha256: ab}\nneeds:\n  - {gear: identifier, major: 3}\n"),
	}
	var got Config
	g.Open = func(_ string, c Config) (http.Handler, error) {
		got = c
		return nil, errors.New("opened")
	}
	ids, models := t.TempDir(), t.TempDir()
	config := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(config, []byte(`{"needs":{"identifier":{"lazy":["phones"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"--need-models", "langid=" + models}, 2, "gear identifier needs --need-data identifier=DIR"},
		{[]string{"--need-data", "identifier=" + ids}, 2, "gear langid needs --need-models langid=DIR"},
		{[]string{"--need-data", "identifier=" + ids, "--need-models", "langid=" + models, "--need-data", "langid=" + ids}, 2, "gear langid reads no data packages"},
		{[]string{"--need-data", "identifier=" + ids, "--need-models", "langid=" + models, "--need-data", "other=" + ids}, 1, "other is not a Gear of the needs chain"},
		{[]string{"--need-data", "identifier=" + ids, "--need-data", "identifier=" + ids}, 2, "identifier given twice"},
		{[]string{"--need-data", "identifier"}, 2, "want GEAR=DIR"},
	} {
		var out, errOut bytes.Buffer
		if code := Main(g, append([]string{"serve", "--port", "1"}, c.args...), &out, &errOut); code != c.code || !strings.Contains(out.String()+errOut.String(), c.out) {
			t.Errorf("%v: %d %q %q", c.args, code, out.String(), errOut.String())
		}
	}
	var out, errOut bytes.Buffer
	args := []string{"serve", "--port", "1", "--config", config, "--need-data", "identifier=" + ids, "--need-models", "langid=" + models}
	if code := Main(g, args, &out, &errOut); code != 1 || !strings.Contains(out.String(), "opened") {
		t.Fatalf("the whole chain placed: %d %q %q", code, out.String(), errOut.String())
	}
	if want := map[string]Needed{"identifier": {Data: ids}, "langid": {Models: models}}; !maps.Equal(got.Needs, want) {
		t.Fatalf("needs %v", got.Needs)
	}
	dir, id, err := got.Need("identifier")
	if err != nil || dir != ids || !id.IsLazy("phones") || id.IsLazy("other") {
		t.Fatalf("identifier: %q %+v %v", dir, id, err)
	}
	dir, lang, err := id.Need("langid")
	if err != nil || dir != "" || lang.Models != models || string(lang.Raw) != "{}" {
		t.Fatalf("langid through identifier: %q %+v %v", dir, lang, err)
	}
	if _, _, err := lang.Need("calendar"); err == nil || !strings.Contains(err.Error(), "--need-data") {
		t.Fatalf("a Gear outside the chain: %v", err)
	}
	unlisted := g
	unlisted.Needs = map[string][]byte{"identifier": g.Needs["identifier"]}
	if code := Main(unlisted, args[:7], &out, &errOut); code != 1 || !strings.Contains(out.String(), "give its manifest in Gear.Needs") {
		t.Fatalf("a chain Gear without its manifest: %d %q", code, out.String())
	}
	extra := g
	extra.Needs = map[string][]byte{"identifier": g.Needs["identifier"], "langid": g.Needs["langid"], "calendar": nil}
	if code := Main(extra, args, &out, &errOut); code != 1 || !strings.Contains(out.String(), "calendar, which no Gear of the chain needs") {
		t.Fatalf("Gear.Needs beyond the chain: %d %q", code, out.String())
	}
}

func TestConfigOfNeededGears(t *testing.T) {
	for _, body := range []string{`{"needs":{"identifier":{"lazy":["["]}}}`, `{"needs":{"identifier":{"needs":{}}}}`, `{"needs":[1]}`} {
		if _, err := ParseConfig([]byte(body)); err == nil {
			t.Errorf("took %s", body)
		}
	}
	c, err := ParseConfig([]byte(`{"own":1}`))
	if err != nil {
		t.Fatal(err)
	}
	c.Needs = map[string]Needed{"identifier": {Data: "/d"}}
	if dir, n, err := c.Need("identifier"); err != nil || dir != "/d" || string(n.Raw) != "{}" || n.Lazy != nil {
		t.Fatalf("a needed Gear without a config: %q %+v %v", dir, n, err)
	}
}

type fakeDatabase struct {
	prepared *[]string
	down     *bool
}

func (f fakeDatabase) Prepare(_ context.Context, gear string, m datapack.Database, migrateURL, url string) error {
	*f.prepared = append(*f.prepared, fmt.Sprint(gear, " ", m.Postgres, " ", migrateURL, " ", url))
	return nil
}

func (f fakeDatabase) Check(context.Context, string) error {
	if f.down != nil && *f.down {
		return errors.New("gone")
	}
	return nil
}

func TestMainPreparesTheDatabasesOfTheChain(t *testing.T) {
	var prepared []string
	g := testGear()
	g.Handler = nil
	g.Manifest = []byte("name: demo\ndatabase: {postgres: 16}\nneeds:\n  - {gear: doc-store, major: 1}\n  - {gear: plain, major: 1}\n")
	g.Needs = map[string][]byte{"doc-store": []byte("database: {postgres: 17, extensions: [vector]}\n"), "plain": []byte("name: plain\n")}
	var got Config
	g.Open = func(_ string, c Config) (http.Handler, error) { got = c; return nil, errors.New("opened") }
	run := func() (int, string) {
		var out, errOut bytes.Buffer
		return Main(g, []string{"serve", "--port", "1"}, &out, &errOut), out.String() + errOut.String()
	}
	if code, out := run(); code != 2 || !strings.Contains(out, "Gear.Databases") {
		t.Fatalf("without migrations: %d %s", code, out)
	}
	g.Databases = map[string]Database{"demo": fakeDatabase{prepared: &prepared}, "doc-store": fakeDatabase{prepared: &prepared}}
	if code, out := run(); code != 2 || !strings.Contains(out, "set GEAR_DATABASE_URL") {
		t.Fatalf("without a URL: %d %s", code, out)
	}
	t.Setenv("GEAR_DATABASE_URL", "postgres://own")
	if code, out := run(); code != 2 || !strings.Contains(out, "set GEAR_NEED_DATABASE_URL_DOC_STORE") {
		t.Fatalf("without the needed Gear's URL: %d %s", code, out)
	}
	t.Setenv("GEAR_NEED_DATABASE_URL_DOC_STORE", "postgres://needed")
	t.Setenv("GEAR_NEED_DATABASE_URL_MIGRATE_DOC_STORE", "postgres://needed-owner")
	code, out := run()
	if want := []string{"demo 16 postgres://own postgres://own", "doc-store 17 postgres://needed-owner postgres://needed"}; code != 1 || !slices.Equal(prepared, want) {
		t.Fatalf("%d %s, prepared %q", code, out, prepared)
	}
	if strings.Contains(out, "postgres://") {
		t.Errorf("a URL is in the log: %s", out)
	}
	_, needed, err := got.Need("doc-store")
	if err != nil || got.Database != "postgres://own" || needed.Database != "postgres://needed" {
		t.Errorf("config %q, needed %q %v", got.Database, needed.Database, err)
	}
	if _, plain, err := got.Need("plain"); err != nil || plain.Database != "" {
		t.Errorf("a Gear without stored data: %q %v", plain.Database, err)
	}
	g.Databases["plain"] = fakeDatabase{}
	if code, out := run(); code != 2 || !strings.Contains(out, "plain") {
		t.Errorf("a database the manifest does not declare: %d %s", code, out)
	}
}

func TestHealthReportsTheDatabase(t *testing.T) {
	down := false
	gears := []placed{{name: "demo", database: fakeDatabase{down: &down}}}
	check, err := watch(gears, false, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(mux(testGear(), false, check, slog.New(slog.NewJSONHandler(io.Discard, nil))))
	defer s.Close()
	for _, want := range []struct {
		down bool
		code int
		body string
	}{{false, 200, `{"status":"ok"}`}, {true, 503, `{"status":"failing","problems":["database: gone"]}`}} {
		down = want.down
		resp, err := http.Get(s.URL + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != want.code || strings.TrimSpace(string(b)) != want.body {
			t.Errorf("down %v: %d %s", want.down, resp.StatusCode, b)
		}
	}
}

func TestHealthReportsStuckCalls(t *testing.T) {
	c, _, cancel, done := startUnix(t, testGear(), false)
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	stuck.Add("wasm pool zx", time.Minute, 1)
	code, body := get(t, c, "/healthz", nil)
	stuck.Add("wasm pool zx", time.Minute, -1)
	if want := `{"status":"failing","problems":["wasm pool zx: 1 call still running 1m0s past its deadline"]}` + "\n"; code != 503 || body != want {
		t.Errorf("a call stuck: %d %q, want 503 %q", code, body, want)
	}
	if code, _ := get(t, c, "/healthz", nil); code != 200 {
		t.Errorf("after the stuck call ended: %d, want 200", code)
	}
}
