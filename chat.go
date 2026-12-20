package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The page's chat box hands a message to the user's own AI command line.
// It may look at files under the home folder (read-only, secrets excluded),
// and change things only through two commands: `daybook` and, when it is
// installed, `cadence`. Both describe themselves through `schema`, so the
// agent needs no instructions beyond being told they exist.

// defaultChatCmd runs Claude Code headless. It can read, list and search
// the home folder, except keys and credentials, and run only daybook,
// cadence and ls. It cannot write files or reach the network.
const defaultChatCmd = `claude -p --model haiku --tools Bash Read Glob Grep --add-dir ~ ` +
	`--allowedTools "Bash(daybook *)" "Bash(cadence *)" "Bash(ls *)" Read Glob Grep ` +
	`--disallowedTools "Read(~/.ssh/**)" "Read(~/.aws/**)" "Read(~/.gnupg/**)" "Read(~/.config/gh/**)" "Read(~/.netrc)" "Read(~/.docker/config.json)" "Read(~/.kube/**)" "Read(~/.config/daybook/**)" "Read(~/Library/Keychains/**)" "Read(**/.env*)" "Read(**/*.pem)" "Read(**/*.key)" ` +
	`--output-format json`

// oldChatCmds are earlier defaults; a config still holding one gets the
// current default, since the user never chose it.
var oldChatCmds = []string{
	`claude -p --model haiku --tools Bash --allowedTools "Bash(daybook *)" "Bash(cadence *)" --output-format json`,
}

var sessionRe = regexp.MustCompile(`^[0-9a-fA-F-]{8,64}$`)

func chatPreamble(cfg Config, viewing string) string {
	now := time.Now()
	var b strings.Builder
	b.WriteString(internalMarker + ` You are the assistant built into the Daybook web page. Daybook is the user's work journal: it writes one report per day from their coding sessions, commits, calendar and finished tasks.

You can look at the user's files: read, list (` + "`ls`" + `) and search anything under their home folder, read-only. Keys and credentials are blocked; do not try to get around that. Use this to answer questions about their folders and projects, or to find a path before changing a setting.

You change things only by running commands:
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
- Daybook finds repositories through the coding sessions; to read commits from one it never saw, ` + "`daybook config add repos <path>`" + `. To leave a folder out entirely, ` + "`daybook config add exclude <path>`" + `.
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
// chatLimit only catches an assistant that hangs while nobody is watching;
// the user stops a turn with the Stop button long before that.
const chatLimit = 2 * time.Hour

func chat(cfg Config, message, session, viewing string) (ChatReply, error) {
	return chatCtx(context.Background(), cfg, message, session, viewing)
}

// chatCtx runs one turn; cancelling ctx stops the assistant and everything
// it started.
func chatCtx(parent context.Context, cfg Config, message, session, viewing string) (ChatReply, error) {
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

	ctx, cancel := context.WithTimeout(parent, chatLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdline)
	// Its own process group, so stopping it also stops the AI command and
	// any daybook command it is running, not only the shell.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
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
	if errors.Is(parent.Err(), context.Canceled) {
		return ChatReply{}, errStopped
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ChatReply{}, fail("", "the assistant was still working after %s and was stopped. Changes it had already made are kept.", chatLimit)
	}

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

// The conversation lives on the server, not in the page: a turn keeps
// running when the page is reloaded or closed, and the page shows the whole
// conversation, and whether a turn is still running, when it comes back.

// ChatMessage is one bubble: me (the user), ai (Markdown), err.
type ChatMessage struct {
	Kind string    `json:"kind"`
	Text string    `json:"text"`
	Time time.Time `json:"t"`
}

// ChatState is the current conversation, kept in chat.json.
type ChatState struct {
	Session  string        `json:"session"`
	Messages []ChatMessage `json:"messages"`
	Busy     bool          `json:"busy"`
	Since    time.Time     `json:"since,omitempty"` // when the running turn started
}

var (
	chatMu   sync.Mutex
	chatNow  ChatState
	chatRan  bool               // chat.json read once
	chatStop context.CancelFunc // stops the running turn
)

var errStopped = errors.New("stopped")

func chatPath() string { return filepath.Join(homeDir(), "chat.json") }

// loadChat must be called with chatMu held.
func loadChat() {
	if chatRan {
		return
	}
	chatRan = true
	if raw, err := os.ReadFile(chatPath()); err == nil {
		_ = json.Unmarshal(raw, &chatNow)
	}
	// A turn that was running when the server stopped will never answer.
	if chatNow.Busy {
		chatNow.Busy = false
		chatNow.Messages = append(chatNow.Messages, ChatMessage{Kind: "err", Text: "Daybook restarted while this was running, so the answer was lost. Changes it had already made are kept; ask again to check.", Time: time.Now()})
	}
	if chatNow.Messages == nil {
		chatNow.Messages = []ChatMessage{}
	}
}

func saveChat() { _ = writeJSON(chatPath(), chatNow) }

func chatRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/chat", func(w http.ResponseWriter, r *http.Request) {
		chatMu.Lock()
		loadChat()
		st := chatNow
		chatMu.Unlock()
		sendJSON(w, 200, st)
	})

	// Starts a turn and returns at once; the page polls GET /api/chat.
	mux.HandleFunc("POST /api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Message string `json:"message"`
			Date    string `json:"date"`
		}
		err := readBody(r, &body)
		msg := strings.TrimSpace(body.Message)
		if err == nil && msg == "" {
			err = usageErr("", "the message is empty.")
		}
		if err != nil {
			sendErr(w, err)
			return
		}
		if _, derr := time.Parse(dateFmt, body.Date); derr != nil {
			body.Date = time.Now().Format(dateFmt)
		}
		chatMu.Lock()
		loadChat()
		if chatNow.Busy {
			chatMu.Unlock()
			sendErr(w, fail("", "the assistant is still working on the last message."))
			return
		}
		chatNow.Busy, chatNow.Since = true, time.Now()
		chatNow.Messages = append(chatNow.Messages, ChatMessage{Kind: "me", Text: msg, Time: time.Now()})
		session := chatNow.Session
		ctx, stop := context.WithCancel(context.Background())
		chatStop = stop
		saveChat()
		st := chatNow
		chatMu.Unlock()

		go func() {
			reply, err := chatCtx(ctx, loadConfig(), msg, session, body.Date)
			// The AI tool may have dropped the old conversation; start a new one
			// rather than failing every message from now on.
			if err != nil && session != "" && !errors.Is(err, errStopped) && strings.Contains(err.Error(), "resume") {
				reply, err = chatCtx(ctx, loadConfig(), msg, "", body.Date)
			}
			chatMu.Lock()
			defer chatMu.Unlock()
			stop()
			chatStop = nil
			chatNow.Busy, chatNow.Since = false, time.Time{}
			if errors.Is(err, errStopped) {
				chatNow.Messages = append(chatNow.Messages, ChatMessage{Kind: "stopped", Time: time.Now()})
			} else if err != nil {
				chatNow.Messages = append(chatNow.Messages, ChatMessage{Kind: "err", Text: err.Error(), Time: time.Now()})
			} else {
				if reply.Session != "" {
					chatNow.Session = reply.Session
				}
				chatNow.Messages = append(chatNow.Messages, ChatMessage{Kind: "ai", Text: reply.Reply, Time: time.Now()})
			}
			saveChat()
		}()
		sendJSON(w, 200, st)
	})

	mux.HandleFunc("POST /api/chat/stop", func(w http.ResponseWriter, r *http.Request) {
		chatMu.Lock()
		if chatStop != nil {
			chatStop()
		}
		chatMu.Unlock()
		sendJSON(w, 200, map[string]any{"ok": true})
	})

	mux.HandleFunc("POST /api/chat/new", func(w http.ResponseWriter, r *http.Request) {
		chatMu.Lock()
		defer chatMu.Unlock()
		loadChat()
		if chatNow.Busy {
			sendErr(w, fail("", "wait for the assistant to finish before starting a new chat."))
			return
		}
		chatNow = ChatState{Messages: []ChatMessage{}}
		saveChat()
		sendJSON(w, 200, chatNow)
	})
}
