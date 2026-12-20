package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// The page's look is two things the user owns: appearance (auto, light or
// dark) is a setting, and a theme is a CSS file loaded after the built-in
// styles, so it can change anything. Most themes only need the variables.

func themePath() string { return filepath.Join(homeDir(), "theme.css") }

const themeVariables = `The page is built on these CSS variables, set on :root for light mode and on
:root[data-dark] for dark mode (the page sets data-dark itself, following the
appearance setting):

  --bg           page background
  --panel        sidebar and boxes
  --line         borders, dividers, hover backgrounds
  --text         body text
  --dim          secondary text
  --accent       links, project headings, primary buttons
  --accent-soft  background of selected and highlighted things
  --warn         problems, the status dot
  --warn-soft    background of problems

A theme that only recolours:

  :root { --bg: #fffdf7; --accent: #8a4b2a; --accent-soft: #f4e6dc; }
  :root[data-dark] { --bg: #16130f; --accent: #e0a37c; --accent-soft: #3a2a20; }

Anything else on the page can be restyled too (fonts, spacing, radius), since
the file is ordinary CSS loaded last. The page cannot load anything from the
internet, so fonts and images in a theme must be installed locally or inlined
as data: URLs.`

func readTheme() string {
	raw, _ := os.ReadFile(themePath())
	return string(raw)
}

func saveTheme(css string) error {
	if strings.TrimSpace(css) == "" {
		if err := os.Remove(themePath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if len(css) > 256<<10 {
		return usageErr("", "the theme is over 256 KB.")
	}
	return writeFile(themePath(), []byte(strings.TrimSpace(css)+"\n"))
}

func cmdTheme(c *Ctx) (any, string, error) {
	modes := 0
	for _, m := range []string{"set", "file", "clear"} {
		if c.Has(m) {
			modes++
		}
	}
	if modes > 1 {
		return nil, "", usageErr("see `daybook theme --help`", "give only one of --set, --file and --clear.")
	}
	switch {
	case c.Has("clear"):
		if err := saveTheme(""); err != nil {
			return nil, "", err
		}
	case c.Has("set"), c.Has("file"):
		css := strings.ReplaceAll(c.Str("set"), `\n`, "\n")
		if c.Has("file") {
			var raw []byte
			var err error
			if c.Str("file") == "-" {
				raw, err = io.ReadAll(os.Stdin)
			} else {
				raw, err = os.ReadFile(expandPath(c.Str("file")))
			}
			if err != nil {
				return nil, "", fail("", "cannot read the theme: %v", err)
			}
			css = string(raw)
		}
		if strings.TrimSpace(css) == "" {
			return nil, "", usageErr("use --clear to go back to the built-in look", "the theme is empty.")
		}
		if err := saveTheme(css); err != nil {
			return nil, "", err
		}
	}
	cfg := loadConfig()
	css := readTheme()
	text := "Appearance: " + cfg.Appearance + " (daybook config set appearance auto|light|dark)\n"
	if strings.TrimSpace(css) == "" {
		text += "Theme: built-in. Set one with `daybook theme --set '<css>'`.\n\n" + themeVariables + "\n"
	} else {
		text += "Theme: " + themePath() + "\n\n" + css
	}
	return map[string]any{"ok": true, "appearance": cfg.Appearance, "path": themePath(), "css": css, "variables": themeVariables}, text, nil
}

func themeRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /theme.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, readTheme())
	})
	mux.HandleFunc("GET /api/theme", func(w http.ResponseWriter, r *http.Request) {
		sendJSON(w, 200, map[string]any{"appearance": loadConfig().Appearance, "css": readTheme(), "variables": themeVariables})
	})
	mux.HandleFunc("PUT /api/theme", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			CSS string `json:"css"`
		}
		err := readBody(r, &body)
		if err == nil {
			err = saveTheme(body.CSS)
		}
		if err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true})
	})
}
