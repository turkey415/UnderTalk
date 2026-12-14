package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"tailscale.com/tsnet"
)

// Asking for access: Headscale gives an unknown device a registration code and
// forgets it after 15 minutes. UnderTalk sends the code to UnderTail, repeats
// it, and gets a new code before the old one runs out.

// codeLife is how long we use one registration code. Shortened in tests.
var codeLife = 12 * time.Minute

type accessView struct {
	Code     string `json:"code"`
	Check    string `json:"check"`
	Sent     bool   `json:"sent"`
	Approved bool   `json:"approved"`
}

func (a *App) requestFile() string { return filepath.Join(a.dir, "request.secret") }

// requestSecret ties our repeated requests together, also across restarts.
func (a *App) requestSecret() (string, error) {
	if b, err := os.ReadFile(a.requestFile()); err == nil && len(b) == 43 {
		return string(b), nil
	}
	b := make([]byte, 32)
	rand.Read(b)
	s := base64.RawURLEncoding.EncodeToString(b)
	return s, os.WriteFile(a.requestFile(), []byte(s), 0o600)
}

func (a *App) clearRequest() { os.Remove(a.requestFile()) }

// checkCode must match check_code in UnderTail's joins.py.
func checkCode(secret string) string {
	h := fmt.Sprintf("%X", sha256.Sum256([]byte(secret)))
	return h[:3] + "-" + h[3:6]
}

func (a *App) askAccess(ctx context.Context, cfg Config, secret, code string) (string, error) {
	body, _ := json.Marshal(map[string]string{"request": secret, "code": code, "name": cfg.Name, "app": "UnderTalk", "os": runtime.GOOS})
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", cmp.Or(cfg.Ask, cfg.Control+"/undertail/join"), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-UnderTail", "1")
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer r.Body.Close()
	var ans struct{ State string }
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&ans); err != nil || r.StatusCode != 200 || ans.State == "" {
		return "", fmt.Errorf("the approval service answered %d", r.StatusCode)
	}
	return ans.State, nil
}

// waitAccess returns once this PC is on the network. again means the waiting
// code is getting old and the caller should start over with a fresh server.
func (a *App) waitAccess(ctx context.Context, ts *tsnet.Server, cfg Config, haveKey bool) (again bool, err error) {
	lc, err := ts.LocalClient()
	if err != nil {
		return false, err
	}
	var (
		start    = time.Now()
		gotCode  time.Time
		lastAsk  time.Time
		approved time.Time
	)
	for {
		st, err := lc.StatusWithoutPeers(ctx)
		if ctx.Err() != nil {
			return false, errors.New("") // cancelled: back to the form, no message
		}
		switch {
		case err != nil:
		case st.BackendState == "Running":
			return false, nil
		case st.AuthURL != "" && haveKey:
			return false, errors.New("the server didn't accept that join key")
		case st.AuthURL != "":
			if gotCode.IsZero() {
				gotCode = time.Now()
			}
			if time.Since(gotCode) > codeLife {
				return true, nil
			}
			if time.Since(lastAsk) < 5*time.Second {
				break
			}
			lastAsk = time.Now()
			secret, err := a.requestSecret()
			if err != nil {
				return false, err
			}
			code := path.Base(strings.TrimRight(st.AuthURL, "/"))
			state, askErr := a.askAccess(ctx, cfg, secret, code)
			if state == "denied" {
				a.clearRequest()
				return false, errors.New("the admin turned down your request")
			}
			if state == "done" {
				if approved.IsZero() {
					approved = time.Now()
				} else if time.Since(approved) > time.Minute {
					// Approved, but for a code we no longer have. Ask again.
					a.clearRequest()
					return true, nil
				}
			}
			v := &accessView{Code: code, Check: checkCode(secret), Sent: askErr == nil, Approved: state == "done" || state == "approved"}
			a.mu.Lock()
			changed := a.access == nil || *a.access != *v
			a.status, a.access = "waiting", v
			a.mu.Unlock()
			if changed {
				a.pushState()
			}
		case time.Since(start) > time.Minute && gotCode.IsZero():
			return false, errors.New("couldn't reach the server, or it didn't accept the key")
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
}
