package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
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

// isLocalHost is true for names that can only mean this computer. Every
// *.localhost name resolves to loopback and no outside DNS can claim one,
// so daybook.localhost is as safe as localhost.
func isLocalHost(host string) bool {
	host = strings.ToLower(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		host == "127.0.0.1" || host == "[::1]" || host == "::1"
}

// localName and lanName are the page's names on this Mac and on the local
// network (published over Bonjour while network access is on).
const (
	localName = "daybook.localhost"
	lanName   = "daybook.local"
)

// hostURL leaves out the port when it is the web's default.
func hostURL(host string, port int) string {
	if port == 80 {
		return "http://" + host
	}
	return fmt.Sprintf("http://%s:%d", host, port)
}

// pageURL is where this Mac opens the page.
func pageURL(port int) string { return hostURL(localName, port) }

// primaryIP is the address other devices on the local network reach this
// Mac at: the first Wi-Fi or Ethernet address (en0 before en1), since the
// default route may leave through a VPN that nobody nearby can reach.
func primaryIP() string {
	ifaces, _ := net.Interfaces()
	sort.Slice(ifaces, func(a, b int) bool { return ifaces[a].Index < ifaces[b].Index })
	for _, ifc := range ifaces {
		if !strings.HasPrefix(ifc.Name, "en") || ifc.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLinkLocalUnicast() && !ipn.IP.IsLoopback() {
				return ipn.IP.String()
			}
		}
	}
	return ""
}

// published is the running Bonjour announcement, so it can be ended
// before the server exits; dns-sd would otherwise outlive it.
var (
	publishMu sync.Mutex
	published *exec.Cmd
)

// unpublish ends the announcement. Called before the server exits.
func unpublish() {
	publishMu.Lock()
	defer publishMu.Unlock()
	if published != nil && published.Process != nil {
		_ = published.Process.Kill()
	}
	published = nil
}

// exitServer ends the announcement, then the process.
func exitServer(code int) {
	unpublish()
	os.Exit(code)
}

// publishName announces daybook.local on the local network with macOS's
// own Bonjour tool, and follows the Mac to a new address when it changes
// network. It runs for as long as the server does.
func publishName(port int) {
	if _, err := exec.LookPath("dns-sd"); err != nil {
		return
	}
	// End the announcement with the server, however it is stopped.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	go func() { <-sig; exitServer(0) }()
	var done chan struct{}
	ip := ""
	for {
		now := primaryIP()
		exited := false
		if done != nil {
			select {
			case <-done:
				exited = true
			default:
			}
		}
		if now != ip || exited || (done == nil && now != "") {
			if done != nil && !exited {
				unpublish()
				<-done
			}
			done, ip = nil, now
			if ip != "" {
				c := exec.Command("dns-sd", "-P", "Daybook", "_http._tcp", "local", strconv.Itoa(port), lanName, ip)
				if c.Start() == nil {
					publishMu.Lock()
					published = c
					publishMu.Unlock()
					done = make(chan struct{})
					go func(c *exec.Cmd, d chan struct{}) { _ = c.Wait(); close(d) }(c, done)
				}
			}
		}
		time.Sleep(30 * time.Second)
	}
}

// tailscaleName is this Mac's MagicDNS name (short form, e.g. "my-mac"),
// when Tailscale is installed and MagicDNS is on; other devices on the
// tailnet reach the page by it.
func tailscaleName() string {
	bin, err := exec.LookPath("tailscale")
	if err != nil {
		bin = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
		if !fileExists(bin) {
			return ""
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "status", "--json").Output()
	if err != nil {
		return ""
	}
	var st struct {
		Self struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
		CurrentTailnet struct {
			MagicDNSEnabled bool `json:"MagicDNSEnabled"`
		} `json:"CurrentTailnet"`
	}
	if json.Unmarshal(out, &st) != nil || !st.CurrentTailnet.MagicDNSEnabled {
		return ""
	}
	name, _, _ := strings.Cut(strings.TrimSuffix(st.Self.DNSName, "."), ".")
	return name
}

func fromLoopback(r *http.Request) bool {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// setAccessCookie remembers the code on the device for 400 days, the most
// browsers keep a cookie. Lax, not Strict: a Strict cookie is held back
// when the page is opened from another app or site (a bookmark on the home
// screen, a link in a message), which showed the lock page as if the code
// had run out. Writes still need the X-Daybook header, which no other site
// can send.
func setAccessCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{Name: tokenCookie, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: 400 * 24 * 3600})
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
		// Each page load starts the 400 days again, so a device in use
		// never has to bring the code back.
		if r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/api/") {
			setAccessCookie(w, cfg.AccessToken)
		}
		return true
	}
	if r.Method == http.MethodGet && ok(r.URL.Query().Get("code")) {
		setAccessCookie(w, cfg.AccessToken)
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
			out = append(out, hostURL(ipn.IP.String(), port))
		}
	}
	sort.Strings(out)
	front := []string{hostURL(lanName, port)}
	if ts := tailscaleName(); ts != "" {
		front = append(front, hostURL(ts, port))
	}
	out = append(front, out...)
	if h, err := os.Hostname(); err == nil && h != "" {
		h = strings.TrimSuffix(h, ".local")
		out = append(out, hostURL(h+".local", port))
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
		exitServer(0)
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
