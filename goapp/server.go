package main

import (
	"bytes"
	"embed"
	"html/template"
	"log"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed templates static
var files embed.FS

const (
	maxNotes      = 100 // oldest notes are dropped beyond this
	maxNoteLength = 280 // in characters
	maxFormBytes  = 16 << 10
)

type note struct {
	Text    string
	Created time.Time
}

// server holds the parsed templates and the in-memory notes.
type server struct {
	env     string // dev, uat or prod
	started time.Time
	pages   map[string]*template.Template

	mu    sync.Mutex
	notes []note // newest first

	stress       *stressWriter // to files, nil unless STRESS_DIR is set
	stdoutStress *stressWriter // to standard output

	vault *vaultClient // nil unless VAULT_ADDR is set
}

// page is the data passed to every template.
type page struct {
	Title string
	Path  string
	Env   string
	Data  any
}

type notesData struct {
	Notes     []note
	Draft     string
	Error     string
	MaxLength int
}

type statusData struct {
	Uptime     time.Duration
	GoVersion  string
	Platform   string
	Goroutines int
	Notes      int
}

// validEnv tells whether env is one that the app can be installed for.
func validEnv(env string) bool {
	return env == "dev" || env == "uat" || env == "prod"
}

func newServer(env string) *server {
	s := &server{env: env, started: time.Now(), pages: map[string]*template.Template{}, stdoutStress: newStdoutStressWriter()}
	for _, name := range []string{"home", "about", "notes", "status", "secrets", "notfound"} {
		s.pages[name] = template.Must(template.ParseFS(files, "templates/layout.html", "templates/"+name+".html"))
	}
	return s
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.static("home", "Home"))
	mux.HandleFunc("GET /about", s.static("about", "About"))
	mux.HandleFunc("GET /notes", s.listNotes)
	mux.HandleFunc("POST /notes", s.addNote)
	mux.HandleFunc("GET /status", s.status)
	mux.HandleFunc("GET /secrets", s.secrets)
	mux.HandleFunc("GET /stress", func(w http.ResponseWriter, r *http.Request) { s.handleStress(w, r, s.stress) })
	mux.HandleFunc("GET /stress-stdout", func(w http.ResponseWriter, r *http.Request) { s.handleStress(w, r, s.stdoutStress) })
	mux.HandleFunc("GET /livez", healthy)
	mux.HandleFunc("GET /readyz", healthy)
	mux.Handle("GET /static/style.css", http.FileServerFS(files))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		s.render(w, r, http.StatusNotFound, "notfound", "Page not found", nil)
	})
	// Rejects form posts sent from other websites.
	return http.NewCrossOriginProtection().Handler(mux)
}

// healthy answers the Kubernetes liveness and readiness probes. The server is
// fully set up before it listens, so being able to respond means it is both live and
// ready. Vault is left out on purpose: only /secrets needs it.
func healthy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write([]byte("ok\n"))
}

// static returns a handler for a page that needs no data.
func (s *server) static(name, title string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.render(w, r, http.StatusOK, name, title, nil)
	}
}

func (s *server) listNotes(w http.ResponseWriter, r *http.Request) {
	s.renderNotes(w, r, http.StatusOK, "", "")
}

func (s *server) addNote(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	// Browsers submit line breaks as CRLF but count them as one character.
	text := strings.TrimSpace(strings.ReplaceAll(r.PostForm.Get("text"), "\r\n", "\n"))
	switch {
	case text == "":
		s.renderNotes(w, r, http.StatusUnprocessableEntity, "", "Write something first.")
		return
	case utf8.RuneCountInString(text) > maxNoteLength:
		s.renderNotes(w, r, http.StatusUnprocessableEntity, text, "That note is too long.")
		return
	}

	s.mu.Lock()
	s.notes = append([]note{{Text: text, Created: time.Now()}}, s.notes...)
	if len(s.notes) > maxNotes {
		s.notes = s.notes[:maxNotes]
	}
	s.mu.Unlock()

	// Redirect so that refreshing the page does not post the note again.
	http.Redirect(w, r, "/notes", http.StatusSeeOther)
}

func (s *server) renderNotes(w http.ResponseWriter, r *http.Request, code int, draft, errMsg string) {
	s.mu.Lock()
	notes := append([]note(nil), s.notes...)
	s.mu.Unlock()
	s.render(w, r, code, "notes", "Notes", notesData{notes, draft, errMsg, maxNoteLength})
}

func (s *server) status(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	count := len(s.notes)
	s.mu.Unlock()
	s.render(w, r, http.StatusOK, "status", "Status", statusData{
		Uptime:     time.Since(s.started).Round(time.Second),
		GoVersion:  runtime.Version(),
		Platform:   runtime.GOOS + "/" + runtime.GOARCH,
		Goroutines: runtime.NumGoroutine(),
		Notes:      count,
	})
}

// render buffers the page first, so a template error never sends half a page.
func (s *server) render(w http.ResponseWriter, r *http.Request, code int, name, title string, data any) {
	var buf bytes.Buffer
	if err := s.pages[name].ExecuteTemplate(&buf, "layout", page{title, r.URL.Path, s.env, data}); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	buf.WriteTo(w)
}
