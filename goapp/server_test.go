package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func get(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w
}

func postNote(h http.Handler, text, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/notes", strings.NewReader(url.Values{"text": {text}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPages(t *testing.T) {
	h := newServer("dev").routes()
	tests := []struct {
		path string
		code int
		want string
	}{
		{"/", 200, "<title>Home"},
		{"/about", 200, "<title>About"},
		{"/notes", 200, "No notes yet"},
		{"/status", 200, "Uptime"},
		{"/livez", 200, "ok"},
		{"/readyz", 200, "ok"},
		{"/static/style.css", 200, "body"},
		{"/missing", 404, "Page not found"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			w := get(h, tt.path)
			if w.Code != tt.code {
				t.Errorf("code = %d, want %d", w.Code, tt.code)
			}
			if !strings.Contains(w.Body.String(), tt.want) {
				t.Errorf("body does not contain %q", tt.want)
			}
		})
	}
}

func TestAddNoteIsEscaped(t *testing.T) {
	h := newServer("dev").routes()
	if w := postNote(h, "<b>hi</b>", ""); w.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want %d", w.Code, http.StatusSeeOther)
	}
	body := get(h, "/notes").Body.String()
	if !strings.Contains(body, "&lt;b&gt;hi&lt;/b&gt;") || strings.Contains(body, "<b>hi</b>") {
		t.Error("note is missing or was not escaped")
	}
}

func TestAddNoteRejected(t *testing.T) {
	tests := []struct {
		name, text, origin string
		code               int
	}{
		{"blank", "  ", "", http.StatusUnprocessableEntity},
		{"too long", strings.Repeat("é", maxNoteLength+1), "", http.StatusUnprocessableEntity},
		{"other website", "hi", "https://evil.example", http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newServer("dev")
			if w := postNote(s.routes(), tt.text, tt.origin); w.Code != tt.code {
				t.Errorf("code = %d, want %d", w.Code, tt.code)
			}
			if len(s.notes) != 0 {
				t.Error("note was saved")
			}
		})
	}
}

func TestLineBreaksCountOnce(t *testing.T) {
	text := "a" + strings.Repeat("\r\n", maxNoteLength-2) + "b"
	if w := postNote(newServer("dev").routes(), text, ""); w.Code != http.StatusSeeOther {
		t.Errorf("code = %d, want %d", w.Code, http.StatusSeeOther)
	}
}

func TestOldNotesAreDropped(t *testing.T) {
	s := newServer("dev")
	h := s.routes()
	for range maxNotes + 5 {
		postNote(h, "x", "")
	}
	if len(s.notes) != maxNotes {
		t.Errorf("got %d notes, want %d", len(s.notes), maxNotes)
	}
}
