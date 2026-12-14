package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/net/netns"
	"tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

// TestAskForAccess runs the real UnderTail against a local control server that
// has just enough of Headscale's API, and approves through its web page.
func TestAskForAccess(t *testing.T) {
	dir := os.Getenv("UNDERTAIL_DIR")
	if dir == "" {
		dir = "../undertail"
	}
	dir, _ = filepath.Abs(dir)
	if _, err := os.Stat(dir + "/undertail/joins.py"); err != nil {
		t.Skip("set UNDERTAIL_DIR to an UnderTail checkout")
	}
	netns.SetEnabled(false)
	defer netns.SetEnabled(true)
	codeLife = 15 * time.Second
	defer func() { codeLife = 12 * time.Minute }()

	control := &testcontrol.Server{DERPMap: integration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		MagicDNSDomain: "test.ts.net", Logf: logger.Discard, RequireAuth: true, AllOnline: true}
	var mu sync.Mutex
	users := []map[string]any{{"id": "1", "name": "boss"}}
	nodes := []map[string]any{}
	expired := map[string]bool{} // codes "Headscale" has forgotten
	reply := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	control.HTTPTestServer = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch p := r.URL.Path; {
		case p == "/" || p == "/undertail/join":
			http.NotFound(w, r)
		case p == "/swagger/v1/openapiv2.json":
			reply(w, 200, map[string]any{"paths": map[string]any{"/api/v1/node/{nodeId}/approve_routes": map[string]any{}}})
		case p == "/api/v1/user" && r.Method == "POST":
			var u map[string]any
			json.NewDecoder(r.Body).Decode(&u)
			u["id"] = fmt.Sprint(len(users) + 1)
			users = append(users, u)
			reply(w, 200, map[string]any{"user": u})
		case p == "/api/v1/user":
			reply(w, 200, map[string]any{"users": users})
		case p == "/api/v1/node":
			reply(w, 200, map[string]any{"nodes": nodes})
		case p == "/api/v1/node/register":
			code := r.URL.Query().Get("key")
			if expired[code] || !control.CompleteAuth("/auth/"+code) {
				reply(w, 500, map[string]any{"message": "node not found in registration cache"})
				return
			}
			n := map[string]any{"id": fmt.Sprint(len(nodes) + 1), "name": "undertalk", "givenName": "undertalk", "user": map[string]any{"id": "1", "name": r.URL.Query().Get("user")}}
			nodes = append(nodes, n)
			reply(w, 200, map[string]any{"node": n})
		case strings.HasPrefix(p, "/api/"):
			reply(w, 500, map[string]any{"message": "no such file or directory: policy"})
		default:
			mu.Unlock() // long polls
			control.ServeHTTP(w, r)
			mu.Lock()
		}
	}))
	control.HTTPTestServer.Start()
	defer control.HTTPTestServer.Close()

	// UnderTail
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().(*net.TCPAddr)
	l.Close()
	tmp := t.TempDir()
	conf := fmt.Sprintf("[headscale]\nurl = %q\napi_key = \"k\"\ndatabase = \"\"\npoll_seconds = 2\n[server]\nport = %d\ndata_dir = %q\nsecure_cookies = false\njoin_requests = true\n",
		control.HTTPTestServer.URL, addr.Port, tmp+"/data")
	os.WriteFile(tmp+"/u.toml", []byte(conf), 0o600)
	tail := func(args ...string) *exec.Cmd {
		c := exec.Command("python3", append([]string{"-m", "undertail", "-c", tmp + "/u.toml"}, args...)...)
		c.Dir, c.Stderr = dir, os.Stderr
		return c
	}
	add := tail("add-login", "boss", "--password-stdin")
	add.Stdin = strings.NewReader("correct horse 1\n")
	if err := add.Run(); err != nil {
		t.Fatal(err)
	}
	srv := tail("serve")
	srv.Stderr = nil
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { srv.Process.Kill(); srv.Wait() }()
	tailURL := fmt.Sprintf("http://127.0.0.1:%d", addr.Port)

	args := []string{"e2e/access.mjs", control.HTTPTestServer.URL, tailURL}
	for i := range 4 {
		a, err := NewApp(t.TempDir(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		// The last one can't reach UnderTail, so its code has to be pasted.
		if i < 3 {
			a.cfg = Config{Control: control.HTTPTestServer.URL, Ask: tailURL + "/api/join-requests"}
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		mux := http.NewServeMux()
		mux.Handle("/", a.UIHandler(ln.Addr().String()))
		mux.HandleFunc("/test-forget", func(w http.ResponseWriter, r *http.Request) { // as after 15 minutes
			mu.Lock()
			expired[r.URL.Query().Get("code")] = true
			mu.Unlock()
		})
		go http.Serve(ln, mux)
		args = append(args, "http://"+ln.Addr().String())
	}
	cmd := exec.Command("node", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Error(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(nodes) != 3 {
		t.Errorf("%d devices registered, want 3", len(nodes))
	}
}
