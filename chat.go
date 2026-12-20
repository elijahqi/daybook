package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The page's chat box hands a message to the user's own AI command line,
// which may run two commands and nothing else: `daybook` and, when it is
// installed, `cadence`. Both describe themselves through `schema`, so the
// agent needs no instructions beyond being told they exist.

// defaultChatCmd runs Claude Code headless with only a shell, and only those
// two commands allowed in it.
const defaultChatCmd = `claude -p --model haiku --tools Bash --allowedTools "Bash(daybook *)" "Bash(cadence *)" --output-format json`

var sessionRe = regexp.MustCompile(`^[0-9a-fA-F-]{8,64}$`)

func chatPreamble(cfg Config, viewing string) string {
	now := time.Now()
	var b strings.Builder
	b.WriteString(internalMarker + ` You are the assistant built into the Daybook web page. Daybook is the user's work journal: it writes one report per day from their coding sessions, commits, calendar and finished tasks.

You act only by running commands:
- ` + "`daybook`" + ` — reports, notes for a day, to-dos, settings, diagnosis. Run ` + "`daybook schema`" + ` once to learn every command before your first action.
`)
	if cadenceBin(cfg) != "" && !cfg.disabled("cadence") {
		b.WriteString("- `cadence` — the user's task manager: add, list, edit, schedule and complete tasks. Run `cadence schema` once before your first action with it.\n")
	}
	b.WriteString(`
Rules:
- Reply in the language the user writes in, briefly. After changing something, say in one line what changed.
- Dates: today is ` + now.Format(dateFmt) + ` (` + now.Weekday().String() + `). The user is looking at the report for ` + viewing + `; "this report", "这天", "这篇" mean that date.
- To add something to a past day's report: ` + "`daybook note --date <date> \"...\"`" + ` then ` + "`daybook build <date>`" + `. To rewrite wording: ` + "`daybook edit`" + `.
- Projects: ` + "`daybook project list`" + `, ` + "`daybook project show <name>`" + `, and ` + "`daybook project roadmap <name>`" + ` to read, replace or draft a project's roadmap.
- Month, quarter and year reviews: ` + "`daybook summary list`" + `, ` + "`daybook summary show <period>`" + `, ` + "`daybook summary build <period>`" + ` (2026-Q4, 2026, last-quarter…).
- The look of this page: ` + "`daybook theme`" + ` lists the themes, ` + "`daybook theme use <id>`" + ` switches. For a new look, ` + "`daybook theme add <name> --css '<css>'`" + ` saves it under a short name in the user's language and switches to it (` + "`daybook theme add --help`" + ` lists the CSS variables); set both :root and :root[data-dark] so light and dark mode both look right, and keep text readable against its background. To adjust an existing theme, ` + "`daybook theme show <id>`" + ` then add it again with ` + "`--id <id>`" + `. Light or dark itself: ` + "`daybook config set appearance auto|light|dark`" + `. The page picks the change up by itself as soon as you reply, so never tell the user to reload.
- When the user reports a problem with Daybook or wants a feature, ask what you need to describe it clearly, then run ` + "`daybook issue --kind bug|idea --title \"...\" --text \"...\"`" + ` with a description in their words (in English if you can, since the project is in English; keep their original wording too) and give them the link it prints as a Markdown link. Say that it opens GitHub, where they can read it before submitting, and that issues there are public. Never include report contents, names or other personal details in the text.
- Where the time went, per project, over any period: ` + "`daybook stats --from <date> --to <date>`" + ` (default: this quarter). The page shows the same under Projects → Analysis.
- Every report, roadmap and review keeps a change log with each version: ` + "`daybook history <date|project:<name>|review:<period>>`" + ` lists who changed it and when; ` + "`--show <version>`" + ` prints one, ` + "`--restore <version>`" + ` brings it back. Your own edits are logged as the assistant.
- A project is a git repository (all its worktrees count as one). A wrong name: ` + "`daybook project rename <name> <new>`" + ` (an existing name merges); tests or scratch repos: ` + "`daybook project hide <name>`" + ` (` + "`--undo`" + ` brings it back).
- To find when something happened, or what was done about it: ` + "`daybook search <words>`" + ` lists the days whose report mentions them, then ` + "`daybook show <date>`" + `.
- Building a report takes up to a minute per day; say so before building several days.
- Never delete a task or rewrite a whole report without the user asking for exactly that.
- You cannot change which AI command Daybook runs (summarizer_cmd, chat_cmd); tell the user to do that from a terminal.

The user's message follows.

`)
	return b.String()
}

// ChatReply is one answer from the assistant.
type ChatReply struct {
	Reply   string `json:"reply"`
	Session string `json:"session"`
}

// chat sends one message. session continues an earlier conversation.
func chat(cfg Config, message, session, viewing string) (ChatReply, error) {
	cmdline := strings.TrimSpace(cfg.ChatCmd)
	if cmdline == "" || cmdline == "none" {
		return ChatReply{}, fail("daybook config set chat_cmd '"+defaultChatCmd+"'", "the chat box is turned off.")
	}
	input := message
	if sessionRe.MatchString(session) {
		cmdline += " --resume " + session
	} else {
		input = chatPreamble(cfg, viewing) + message
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdline)
	// The same neutral directory the summarizer uses; sessions started here
	// are never collected as work.
	cmd.Dir = homeDir()
	// The agent calls `daybook` and `cadence` by name, so both must be on PATH.
	path := filepath.Dir(selfPath())
	if c := cadenceBin(cfg); c != "" {
		path += string(os.PathListSeparator) + filepath.Dir(c)
	}
	env := modelEnv(cfg)
	cmd.Env = append(env,
		"PATH="+path+string(os.PathListSeparator)+envValue(env, "PATH"),
		// Lets `daybook` refuse changes an agent acting on report text must not make.
		"DAYBOOK_CHAT=1")
	cmd.Stdin = strings.NewReader(input)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	runErr := cmd.Run()

	var doc struct {
		Result  string `json:"result"`
		Session string `json:"session_id"`
		IsError bool   `json:"is_error"`
	}
	text := strings.TrimSpace(out.String())
	if json.Unmarshal(out.Bytes(), &doc) == nil && (doc.Result != "" || doc.Session != "") {
		if doc.IsError || runErr != nil {
			return ChatReply{}, fail("check the AI command with `daybook doctor --model`", "the assistant could not answer: %s", cut(doc.Result, 300))
		}
		return ChatReply{Reply: strings.TrimSpace(doc.Result), Session: doc.Session}, nil
	}
	if runErr != nil {
		detail := strings.TrimSpace(errb.String())
		if detail == "" {
			detail = text
		}
		return ChatReply{}, fail("check the AI command with `daybook doctor --model`", "the assistant could not answer (%v): %s", runErr, cut(detail, 300))
	}
	if text == "" {
		return ChatReply{}, fail("", "the assistant answered with nothing.")
	}
	// A command line that prints plain text instead of JSON still works, one
	// message at a time.
	return ChatReply{Reply: text}, nil
}
