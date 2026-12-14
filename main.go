// UnderTalk: chat, voice and screen sharing over a private Headscale network.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"tailscale.com/envknob"
)

//go:embed web
var webFS embed.FS

// defaultControl is filled in for new people; they can still change it.
const defaultControl = "https://khan.thegxl.com"

type Config struct {
	Control string `json:"control"` // Headscale address
	Name    string `json:"name"`
	Ask     string `json:"ask,omitempty"` // where to ask for access, if not <control>/undertail/join
}

func main() {
	base, _ := os.UserConfigDir()
	dir := flag.String("dir", filepath.Join(base, "undertalk"), "data folder")
	ui := flag.String("ui", "127.0.0.1:7448", "address of the local window (loopback only)")
	noOpen := flag.Bool("no-open", false, "don't open the window")
	verbose := flag.Bool("v", false, "log the network layer")
	flag.Parse()

	if host, _, err := net.SplitHostPort(*ui); err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("-ui must be a loopback address such as 127.0.0.1:7448")
	}
	envknob.SetNoLogsNoSupport() // never upload logs to Tailscale

	ln, err := net.Listen("tcp", *ui)
	if err != nil {
		log.Printf("UnderTalk looks to be running already (%v)", err)
		if !*noOpen {
			openBrowser("http://" + *ui)
		}
		return
	}
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		log.Fatal(err)
	}
	app, err := NewApp(*dir, *verbose)
	if err != nil {
		log.Fatal(err)
	}
	defer app.Close()
	go http.Serve(ln, app.UIHandler(ln.Addr().String()))
	url := "http://" + ln.Addr().String()
	fmt.Println("UnderTalk is at", url)
	if app.cfg.Control != "" {
		go app.Join("")
	}
	if !*noOpen {
		openBrowser(url)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
}

func (a *App) saveConfig() error {
	b, _ := json.MarshalIndent(a.cfg, "", "  ")
	return os.WriteFile(filepath.Join(a.dir, "config.json"), b, 0o600)
}

// UIHandler serves the window. Other websites open in the same browser must
// not be able to reach it, so both Host and Origin are checked.
func (a *App) UIHandler(host string) http.Handler {
	sub, _ := fs.Sub(webFS, "web")
	files := http.FileServerFS(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "wrong host", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; media-src blob: 'self'; frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path == "/ws" {
			if r.Header.Get("Origin") != "http://"+host {
				http.Error(w, "wrong origin", http.StatusForbidden)
				return
			}
			a.serveUI(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
}

func openBrowser(url string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		c = exec.Command("open", url)
	default:
		c = exec.Command("xdg-open", url)
	}
	if err := c.Start(); err == nil {
		go c.Wait()
	}
}
