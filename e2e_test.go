package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/net/netns"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

type recorder struct {
	mu  sync.Mutex
	log []string
}

func (r *recorder) add(f string, v ...any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.log = append(r.log, fmt.Sprintf(f, v...))
	return nil
}
func (r *recorder) Move(x, y float64) error    { return r.add("move %.2f %.2f", x, y) }
func (r *recorder) Button(b int, d bool) error { return r.add("button %d %v", b, d) }
func (r *recorder) Wheel(x, y float64) error   { return r.add("wheel %v %v", x, y) }
func (r *recorder) Key(c uint16, d bool) error { return r.add("key %d %v", c, d) }
func (r *recorder) Close()                     { r.add("close") }
func (r *recorder) text() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.log, "\n")
}

// TestEndToEnd drives three real windows over a real (local) private network.
// It needs Chrome, Node and `npm i` in e2e/; input goes to a recorder.
func TestEndToEnd(t *testing.T) {
	if _, err := os.Stat("e2e/node_modules"); err != nil {
		t.Skip("run npm i in e2e first")
	}
	netns.SetEnabled(false)
	defer netns.SetEnabled(true)
	control := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		MagicDNSDomain: "test.ts.net", Logf: logger.Discard, RequireAuthKey: "good-key", AllOnline: true}
	control.HTTPTestServer = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" { // testcontrol panics when a local port scanner looks in
			http.NotFound(w, r)
			return
		}
		control.ServeHTTP(w, r)
	}))
	control.HTTPTestServer.Start()
	defer control.HTTPTestServer.Close()

	rec := &recorder{}
	newInjector = func(w, h int) (Injector, error) { rec.add("open %v", w > 0 && h > 0); return rec, nil }
	defer func() { newInjector = openInjector }()

	var apps []*App
	args := []string{"e2e/drive.mjs", control.HTTPTestServer.URL}
	for range 3 {
		a, err := NewApp(t.TempDir(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		go http.Serve(ln, a.UIHandler(ln.Addr().String()))
		apps = append(apps, a)
		args = append(args, "http://"+ln.Addr().String())
	}

	// All the while, the third PC sends input nobody allowed.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
				apps[2].broadcast(Wire{T: "input", Input: &Input{K: "key", Code: "F9", Down: true}})
			}
		}
	}()
	// Another website must not reach the window's socket.
	req, _ := http.NewRequest("GET", args[2]+"/ws", nil)
	req.Header.Set("Origin", "https://evil.example")
	if r, err := http.DefaultClient.Do(req); err != nil || r.StatusCode != 403 {
		t.Errorf("foreign origin: %v %v", r, err)
	}

	cmd := exec.Command("node", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Errorf("window test: %v", err)
	}
	got := rec.text()
	t.Log("injected:\n" + got)
	// Pointer moves can land anywhere between the other events.
	var rest []string
	for _, l := range strings.Split(got, "\n") {
		if !strings.HasPrefix(l, "move ") {
			rest = append(rest, l)
		}
	}
	want := []string{"open true", "button 0 true", "button 0 false",
		"button 0 true", "button 2 true", "button 2 false", "button 0 false",
		"wheel 0 1", "key 30 true", "key 30 false",
		"key 42 true", "key 42 false", "close"} // Shift was still held when control was taken back
	if !slices.Equal(rest, want) {
		t.Errorf("got %q, want %q", rest, want)
	}
	if !strings.Contains(got, "move 0.50 0.50") {
		t.Error("the pointer did not go to the middle of the screen")
	}
	if strings.Contains(got, "key 67") {
		t.Error("input from a PC without permission was injected")
	}
	if i := strings.Index(got, "close"); i >= 0 && strings.Count(got, "\n") > strings.Count(got[:i], "\n") {
		t.Error("input injected after control ended")
	}
}

func TestStoreRejectsForgery(t *testing.T) {
	a, _ := OpenStore(t.TempDir())
	dir := t.TempDir()
	b, _ := OpenStore(dir)
	m1, _ := a.Say("general", "ann", "one")
	m2, _ := a.Say("general", "ann", "two")
	if add, gap := b.Add([]*Message{m2}); len(add) != 0 || !gap {
		t.Fatal("accepted a message with a gap before it")
	}
	bad := *m1
	bad.Text = "changed"
	if add, _ := b.Add([]*Message{&bad}); len(add) != 0 {
		t.Fatal("accepted a changed message")
	}
	if add, _ := b.Add([]*Message{m1, m2, m1}); len(add) != 2 {
		t.Fatal("did not accept genuine messages once")
	}
	if b2, _ := OpenStore(dir); len(b2.msgs) != 2 {
		t.Fatal("history was not kept")
	}
}
