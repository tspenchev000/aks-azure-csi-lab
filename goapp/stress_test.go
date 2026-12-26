package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func testStress(dir, host string) *server {
	s := newServer("dev")
	s.stress = &stressWriter{path: filepath.Join(dir, "stress-"+host+".log"), host: host}
	return s
}

func TestStressDisabled(t *testing.T) {
	if w := get(newServer("dev").routes(), "/stress"); w.Code != http.StatusNotFound {
		t.Errorf("code = %d, want %d", w.Code, http.StatusNotFound)
	}
}

// Two replicas write to their own files, and every line arrives once.
func TestStressTwoWriters(t *testing.T) {
	dir := t.TempDir()
	a, b := testStress(dir, "pod-0"), testStress(dir, "pod-1")
	for _, s := range []*server{a, b} {
		if w := get(s.routes(), "/stress?count=12&min=0&max=1ms"); w.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want %d: %s", w.Code, http.StatusAccepted, w.Body)
		}
	}
	a.stress.wg.Wait()
	b.stress.wg.Wait()

	for _, host := range []string{"pod-0", "pod-1"} {
		data, err := os.ReadFile(filepath.Join(dir, "stress-"+host+".log"))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		if len(lines) != 12 {
			t.Fatalf("%s: got %d lines, want 12:\n%s", host, len(lines), data)
		}
		for i, line := range lines {
			re := regexp.MustCompile(fmt.Sprintf(`^\S+ %s run=\d{8}T\d{6} seq=%02d/12$`, host, i+1))
			if !re.MatchString(line) {
				t.Errorf("%s line %d = %q", host, i+1, line)
			}
		}
	}
}

func TestStressStdout(t *testing.T) {
	s := newServer("dev")
	var out bytes.Buffer
	s.stdoutStress = &stressWriter{out: &out, host: "pod-0"}
	if w := get(s.routes(), "/stress-stdout?count=3&min=0"); w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), "standard output") {
		t.Fatalf("code = %d, body = %q", w.Code, w.Body.String())
	}
	s.stdoutStress.wg.Wait()

	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want 3:\n%s", len(lines), out.String())
	}
	for i, line := range lines {
		var m struct {
			Msg, Pod, Run string
			Seq, Count    int
		}
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %d: %v: %s", i+1, err, line)
		}
		if m.Msg != "stress" || m.Pod != "pod-0" || m.Run == "" || m.Seq != i+1 || m.Count != 3 {
			t.Errorf("line %d = %s", i+1, line)
		}
	}
}

func TestStressAlreadyRunning(t *testing.T) {
	s := testStress(t.TempDir(), "pod-0")
	h := s.routes()
	get(h, "/stress?count=3&min=20ms")
	defer s.stress.wg.Wait()
	w := get(h, "/stress")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "still running, 0 of 3") {
		t.Errorf("code = %d, body = %q", w.Code, w.Body.String())
	}
}

func TestStressSettings(t *testing.T) {
	tests := []struct {
		query    string
		ok       bool
		count    int
		min, max time.Duration
	}{
		{"", true, 1000, 500 * time.Millisecond, time.Second},
		{"count=50000&min=0&max=5ms", true, 50000, 0, 5 * time.Millisecond},
		{"min=10ms", true, 1000, 10 * time.Millisecond, 10 * time.Millisecond},
		{"min=2s", true, 1000, 2 * time.Second, 2 * time.Second},
		{"max=5ms", true, 1000, 5 * time.Millisecond, 5 * time.Millisecond},
		{"count=0", false, 0, 0, 0},
		{"count=x", false, 0, 0, 0},
		{"min=10", false, 0, 0, 0},
		{"min=-1ms", false, 0, 0, 0},
		{"max=2m", false, 0, 0, 0},
		{"min=20ms&max=10ms", false, 0, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			run, err := parseStressRun(httptest.NewRequest("GET", "/stress?"+tt.query, nil))
			if (err == nil) != tt.ok {
				t.Fatalf("err = %v, want ok = %v", err, tt.ok)
			}
			if tt.ok && (run.count != tt.count || run.minDelay != tt.min || run.maxDelay != tt.max) {
				t.Errorf("got %d %v %v, want %d %v %v", run.count, run.minDelay, run.maxDelay, tt.count, tt.min, tt.max)
			}
		})
	}
}

func TestStressBadSettings(t *testing.T) {
	s := testStress(t.TempDir(), "pod-0")
	if w := get(s.routes(), "/stress?count=0"); w.Code != http.StatusBadRequest {
		t.Errorf("code = %d, want %d", w.Code, http.StatusBadRequest)
	}
	if s.stress.running {
		t.Error("a run was started")
	}
}
