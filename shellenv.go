package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Model commands need what the user's terminal has. launchd and the menu bar
// app start Daybook without reading ~/.zshrc, so anything set there — a
// CLAUDE_CODE_OAUTH_TOKEN, an API key, a proxy, PATH entries — is missing and
// `claude -p` fails with an expired login that works fine in a terminal.
//
// So model commands run with the environment an interactive login shell ends
// up with. It is read fresh in each process, held in memory and handed only to
// the model command; nothing is written to disk.

const envMarker = "\n__DAYBOOK_ENV__\n"

var (
	shellEnvOnce sync.Once
	shellEnvVars []string
)

// loginShellEnv returns the variables of an interactive login shell, or nil
// when it cannot be read.
func loginShellEnv() []string {
	shellEnvOnce.Do(func() {
		shell := os.Getenv("SHELL")
		if shell == "" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// Whatever the rc files print comes before the marker and is dropped.
		cmd := exec.CommandContext(ctx, shell, "-l", "-i", "-c", `printf '`+strings.ReplaceAll(envMarker, "\n", `\n`)+`'; env -0`)
		cmd.Stdin = nil
		cmd.Dir = homeDirOS()
		var out bytes.Buffer
		cmd.Stdout = &out
		if err := cmd.Run(); err != nil {
			return
		}
		raw := out.String()
		i := strings.LastIndex(raw, envMarker)
		if i < 0 {
			return
		}
		var vars []string
		for _, kv := range strings.Split(raw[i+len(envMarker):], "\x00") {
			if k, _, ok := strings.Cut(kv, "="); ok && k != "" && !strings.HasPrefix(k, "_") && k != "SHLVL" && k != "PWD" && k != "OLDPWD" {
				vars = append(vars, kv)
			}
		}
		shellEnvVars = vars
	})
	return shellEnvVars
}

func homeDirOS() string {
	h, _ := os.UserHomeDir()
	return h
}

// modelEnv is the environment for a model command: this process's, with the
// login shell's on top when shell_env is on. Daybook's own variables always
// come from this process.
func modelEnv(cfg Config) []string {
	env := map[string]string{}
	order := []string{}
	set := func(kv string) {
		k, v, _ := strings.Cut(kv, "=")
		if _, seen := env[k]; !seen {
			order = append(order, k)
		}
		env[k] = v
	}
	for _, kv := range os.Environ() {
		set(kv)
	}
	if cfg.ShellEnv != "off" {
		for _, kv := range loginShellEnv() {
			if !strings.HasPrefix(kv, "DAYBOOK_") {
				set(kv)
			}
		}
	}
	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+env[k])
	}
	return out
}

// envValue reads one variable out of an environment list.
func envValue(env []string, key string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == key {
			v = val
		}
	}
	return v
}

// onModelPath says whether prog can be found by a model command.
func onModelPath(cfg Config, prog string) bool {
	if strings.Contains(prog, "/") {
		_, err := os.Stat(prog)
		return err == nil
	}
	for _, dir := range filepath.SplitList(envValue(modelEnv(cfg), "PATH")) {
		if st, err := os.Stat(filepath.Join(dir, prog)); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return true
		}
	}
	return false
}
