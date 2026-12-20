package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Files and images attached in the chat box are kept under uploads/ for the
// current conversation; the assistant reads them with its file tools. A new
// chat clears them.

const maxUpload = 25 << 20

// Attachment is one file sent with a message.
type Attachment struct {
	Name  string `json:"name"`  // as the user's file was called
	File  string `json:"file"`  // name under uploads/
	Image bool   `json:"image"` // shown as a thumbnail
	Size  int64  `json:"size"`
}

var uploadRe = regexp.MustCompile(`^[0-9a-f]{12}-[^/\\]{1,120}$`)

func uploadsDir() string { return filepath.Join(homeDir(), "uploads") }

func isImageName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

// attachmentNote is what the assistant is told about the files.
func attachmentNote(atts []Attachment) string {
	if len(atts) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[The user attached these files. Read them with your file tool before answering:")
	for _, a := range atts {
		b.WriteString("\n- " + filepath.Join(uploadsDir(), a.File) + " (" + a.Name + ")")
	}
	b.WriteString("]")
	return b.String()
}

func uploadRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/chat/upload", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimSpace(filepath.Base(r.URL.Query().Get("name")))
		if name == "" || name == "." || name == "/" {
			name = "pasted.png"
		}
		if len([]rune(name)) > 100 {
			name = string([]rune(name)[:100])
		}
		file := newID() + "-" + safeName(name)
		if err := os.MkdirAll(uploadsDir(), 0o700); err != nil {
			sendErr(w, err)
			return
		}
		f, err := os.OpenFile(filepath.Join(uploadsDir(), file), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
		if err != nil {
			sendErr(w, err)
			return
		}
		n, err := io.Copy(f, http.MaxBytesReader(w, r.Body, maxUpload))
		f.Close()
		if err != nil {
			_ = os.Remove(filepath.Join(uploadsDir(), file))
			sendErr(w, fail("", "the file could not be uploaded (at most 25 MB): %v", err))
			return
		}
		sendJSON(w, 200, Attachment{Name: name, File: file, Image: isImageName(name), Size: n})
	})

	mux.HandleFunc("GET /uploads/{file}", func(w http.ResponseWriter, r *http.Request) {
		file := r.PathValue("file")
		if !uploadRe.MatchString(file) {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(filepath.Join(uploadsDir(), file))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		if !isImageName(file) {
			w.Header().Set("Content-Disposition", "attachment")
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, file, time.Time{}, f)
	})
}

// clearUploads removes the attachments of the conversation that ended.
func clearUploads() { _ = os.RemoveAll(uploadsDir()) }
