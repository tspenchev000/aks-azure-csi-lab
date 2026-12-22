package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func testStress(path, host string, delay time.Duration) *server {
	s := newServer()
	s.stress = &stressWriter{path: path, host: host, count: 5, minDelay: delay, maxDelay: delay}
	return s
}

func TestStressDisabled(t *testing.T) {
	if w := get(newServer().routes(), "/stress"); w.Code != http.StatusNotFound {
		t.Errorf("code = %d, want %d", w.Code, http.StatusNotFound)
	}
}

// Two replicas write to the same file, and every line arrives once.
func TestStressTwoWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stress.log")
	a, b := testStress(path, "pod-0", time.Millisecond), testStress(path, "pod-1", time.Millisecond)
	for _, s := range []*server{a, b} {
		if w := get(s.routes(), "/stress"); w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want %d", w.Code, http.StatusAccepted)
		}
	}
	a.stress.wg.Wait()
	b.stress.wg.Wait()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 10 {
		t.Fatalf("got %d lines, want 10:\n%s", len(lines), data)
	}
	for _, host := range []string{"pod-0", "pod-1"} {
		for i := 1; i <= 5; i++ {
			re := regexp.MustCompile(fmt.Sprintf(`(?m)^\S+ %s run=\d{8}T\d{6} seq=%04d/5$`, host, i))
			if !re.Match(data) {
				t.Errorf("missing line %d of %s", i, host)
			}
		}
	}
}

func TestStressAlreadyRunning(t *testing.T) {
	s := testStress(filepath.Join(t.TempDir(), "stress.log"), "pod-0", 20*time.Millisecond)
	h := s.routes()
	get(h, "/stress")
	defer s.stress.wg.Wait()
	w := get(h, "/stress")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "still running") {
		t.Errorf("code = %d, body = %q", w.Code, w.Body.String())
	}
}
