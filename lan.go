package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
)

// By default the page answers on localhost only. With listen set to lan it
// also answers other devices on the network, but only those that opened the
// link with the access code once: that sets a cookie for this address. The
// page can run commands on this computer (through approved proposals) and
// read its files (through the assistant), so it is never open without it.

const tokenCookie = "daybook_access"

func newToken() string {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// ensureToken gives the config an access code if it has none.
func ensureToken(cfg *Config) {
	if cfg.AccessToken == "" {
		cfg.AccessToken = newToken()
		_ = saveConfig(*cfg)
	}
}

func isLocalHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "[::1]" || host == "::1"
}

func fromLoopback(r *http.Request) bool {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// lanAllowed reports whether a request from another device may in, and sets
// the cookie when it brought the code in the address.
func lanAllowed(w http.ResponseWriter, r *http.Request) bool {
	cfg := loadConfig()
	if cfg.Listen != "lan" || cfg.AccessToken == "" {
		return false
	}
	ok := func(v string) bool {
		return v != "" && subtle.ConstantTimeCompare([]byte(v), []byte(cfg.AccessToken)) == 1
	}
	if c, err := r.Cookie(tokenCookie); err == nil && ok(c.Value) {
		return true
	}
	if r.Method == http.MethodGet && ok(r.URL.Query().Get("code")) {
		http.SetCookie(w, &http.Cookie{Name: tokenCookie, Value: cfg.AccessToken, Path: "/", HttpOnly: true,
			SameSite: http.SameSiteStrictMode, MaxAge: 400 * 24 * 3600})
		// Drop the code from the address bar and history.
		q := r.URL.Query()
		q.Del("code")
		u := *r.URL
		u.RawQuery = q.Encode()
		http.Redirect(w, r, u.String(), http.StatusFound)
		return false
	}
	return false
}

// lanAddresses lists the addresses other devices can use for this computer.
func lanAddresses(port int) []string {
	var out []string
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil || ipn.IP.IsLinkLocalUnicast() {
				continue
			}
			out = append(out, fmt.Sprintf("http://%s:%d", ipn.IP, port))
		}
	}
	sort.Strings(out)
	if h, err := os.Hostname(); err == nil && h != "" {
		h = strings.TrimSuffix(h, ".local")
		out = append(out, fmt.Sprintf("http://%s.local:%d", h, port))
	}
	return out
}

// restartServer makes launchd start the server again, so a new listen
// setting takes effect. It only exits when launchd will bring it back.
func restartServer() bool {
	if os.Getenv("XPC_SERVICE_NAME") != labelServe {
		return false
	}
	go func() {
		time.Sleep(700 * time.Millisecond)
		os.Exit(0)
	}()
	return true
}

func lanRoutes(mux *http.ServeMux, port int) {
	mux.HandleFunc("GET /api/lan", func(w http.ResponseWriter, r *http.Request) {
		cfg := loadConfig()
		res := map[string]any{"listen": cfg.Listen, "port": port, "addresses": []string{}}
		// The code is shown only on this computer, never to another device.
		if cfg.Listen == "lan" && fromLoopback(r) {
			ensureToken(&cfg)
			links := []string{}
			for _, a := range lanAddresses(port) {
				links = append(links, a+"/?code="+cfg.AccessToken)
			}
			res["addresses"], res["code"] = links, cfg.AccessToken
		}
		sendJSON(w, 200, res)
	})

	mux.HandleFunc("PUT /api/lan", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Listen string `json:"listen"`
			Renew  bool   `json:"renew"`
		}
		if err := readBody(r, &body); err != nil {
			sendErr(w, err)
			return
		}
		// Only from this computer: another device must not widen or keep its own access.
		if !fromLoopback(r) {
			sendErr(w, fail("", "network access is changed on the computer Daybook runs on."))
			return
		}
		cfg := loadConfig()
		if body.Renew {
			cfg.AccessToken = newToken()
		}
		changed := false
		if body.Listen != "" && body.Listen != cfg.Listen {
			if err := configSet(&cfg, "listen", body.Listen, "set"); err != nil {
				sendErr(w, err)
				return
			}
			changed = true
		}
		if cfg.Listen == "lan" && cfg.AccessToken == "" {
			cfg.AccessToken = newToken()
		}
		if err := saveConfig(cfg); err != nil {
			sendErr(w, err)
			return
		}
		restarting := changed && restartServer()
		sendJSON(w, 200, map[string]any{"ok": true, "restarting": restarting, "needsRestart": changed && !restarting})
	})
}

const lockedPage = `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Daybook</title><body style="font:15px -apple-system,system-ui,sans-serif;max-width:460px;margin:80px auto;padding:0 20px;color:#333">
<h2>Daybook</h2><p>This page needs the access link. On the computer Daybook runs on, open Settings → Network access and open the link shown there on this device.</p>
<p style="color:#888">需要访问链接。请在运行 Daybook 的电脑上打开 设置 → 局域网访问，把那里的链接在这台设备上打开。</p></body>`
