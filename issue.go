package main

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"sort"
	"strings"
)

// Problems are reported as GitHub issues on the project. Daybook never posts
// anything itself: it builds a link to GitHub's new-issue form, filled in
// with the user's description and a short, redacted description of the
// installation. The user reads it in the browser and submits it there, or
// does not.
//
// Redacted means: no report text, no prompts, no commit messages, no notes,
// no setting values; the home folder, user name and machine name are
// replaced, and remotes are counted, not named.

// redact removes what would identify the user or their machine.
func redact(s string, cfg Config) string {
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		s = strings.ReplaceAll(s, h, "~")
	}
	if u, err := user.Current(); err == nil && len(u.Username) > 2 {
		s = strings.ReplaceAll(s, u.Username, "<user>")
	}
	for _, name := range []string{cfg.Host, hostname()} {
		if len(name) > 2 {
			s = strings.ReplaceAll(s, name, "<host>")
		}
	}
	for _, r := range cfg.Remotes {
		for _, v := range []string{r.Name, r.Target} {
			if len(v) > 2 {
				s = strings.ReplaceAll(s, v, "<remote>")
			}
		}
	}
	return s
}

func hostname() string {
	h, _ := os.Hostname()
	return strings.TrimSuffix(h, ".local")
}

func osDescription() string {
	if runtime.GOOS == "darwin" {
		if out, err := exec.Command("sw_vers", "-productVersion").Output(); err == nil {
			return "macOS " + strings.TrimSpace(string(out)) + " " + runtime.GOARCH
		}
	}
	return runtime.GOOS + " " + runtime.GOARCH
}

// diagnostics is what goes under the user's description.
func diagnostics(cfg Config) string {
	var b strings.Builder
	fmt.Fprintf(&b, "- Daybook %s (%s install), %s\n", Version, currentInstall().Kind, osDescription())
	fmt.Fprintf(&b, "- Role: %s, remotes: %d, interface: %s, appearance: %s\n", cfg.Role, len(cfg.Remotes), cfg.UILanguage, cfg.Appearance)

	var changed []string
	for _, k := range configKeys(cfg) {
		if k.Changed {
			changed = append(changed, k.Key)
		}
	}
	sort.Strings(changed)
	if len(changed) > 0 {
		fmt.Fprintf(&b, "- Settings changed from the default (values left out): %s\n", strings.Join(changed, ", "))
	}

	b.WriteString("\nChecks:\n")
	for _, c := range doctor(cfg, false) {
		line := fmt.Sprintf("- %s: %s", c.Name, c.State)
		if c.State == "problem" {
			line += " — " + cut(c.Detail, 200)
		}
		b.WriteString(line + "\n")
	}
	if last := loadState().LastBuildError; last != "" {
		b.WriteString("\nLast report error: " + cut(last, 300) + "\n")
	}
	return redact(b.String(), cfg)
}

// issueURL is the new-issue form of the project, filled in. A bug carries
// the diagnostics; an idea only the version.
func issueURL(cfg Config, kind, title, text string) (string, string) {
	text = strings.TrimSpace(text)
	var body string
	if kind == "idea" {
		if text == "" {
			text = "<!-- What would you like Daybook to do, and what for? -->"
		}
		body = text + "\n\n---\nDaybook " + Version + ", " + osDescription() + "\n"
	} else {
		if text == "" {
			text = "<!-- What happened, and what did you expect? -->"
		}
		body = text + "\n\n---\n<details><summary>About this installation (sent by Daybook, nothing personal)</summary>\n\n" +
			diagnostics(cfg) + "\n</details>\n"
	}
	if t := strings.TrimSpace(title); t == "" {
		title = map[bool]string{true: "Idea: ", false: "Bug: "}[kind == "idea"]
	} else if !strings.Contains(strings.ToLower(t), "bug") && !strings.Contains(strings.ToLower(t), "idea") {
		title = map[bool]string{true: "Idea: ", false: "Bug: "}[kind == "idea"] + t
	}
	q := url.Values{"title": {title}, "body": {body}}
	u := projectURL(cfg) + "/issues/new?" + q.Encode()
	// Browsers and GitHub cut very long links; the description comes first,
	// so trim the diagnostics rather than the user's words.
	for len(u) > 7500 && len(body) > len(text)+200 {
		body = body[:len(body)-500] + "\n…\n</details>\n"
		q.Set("body", body)
		u = projectURL(cfg) + "/issues/new?" + q.Encode()
	}
	return u, body
}

func issueCommand() *Cmd {
	return &Cmd{
		Path:    []string{"issue"},
		Summary: "Make a link that reports a bug or suggests a feature on the project's GitHub.",
		Discussion: "Prints a link to a new GitHub issue filled in with the description and a redacted summary of this installation " +
			"(version, macOS, which checks fail; no report text, prompts, setting values, paths or machine names). " +
			"Nothing is sent: the user opens the link, reads it, and submits it on GitHub, where it is public. " +
			"An agent should write the description in the user's words, show the link, and say it is public.",
		Opts: []Opt{
			{Name: "kind", Value: "bug|idea", Summary: "A bug (default; adds the installation summary) or an idea for a feature (adds only the version)."},
			{Name: "title", Value: "text", Summary: "Issue title."},
			{Name: "text", Value: "text", Summary: "What happened and what was expected."},
			{Name: "open", Summary: "Open the link in the browser."},
		},
		Examples: []string{
			`daybook issue --title "Lark events missing" --text "Meetings from my Lark calendar no longer show up since Monday." --open`,
			`daybook issue --kind idea --title "Weekly report" --text "A short report every Friday that sums up the week." --open`,
		},
		Run: func(c *Ctx) (any, string, error) {
			cfg := loadConfig()
			kind := c.Str("kind")
			if kind != "" && kind != "bug" && kind != "idea" {
				return nil, "", usageErr("", "--kind is bug or idea, not %q.", kind)
			}
			u, body := issueURL(cfg, kind, c.Str("title"), strings.ReplaceAll(c.Str("text"), `\n`, "\n"))
			if c.Has("open") {
				_ = exec.Command("open", u).Start()
			}
			return map[string]any{"ok": true, "url": u, "body": body},
				"Open this link to review and submit the report on GitHub (issues there are public):\n\n" + u + "\n", nil
		},
	}
}

func issueRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/issue", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		u, body := issueURL(loadConfig(), q.Get("kind"), q.Get("title"), q.Get("text"))
		sendJSON(w, 200, map[string]any{"url": u, "body": body})
	})
}
