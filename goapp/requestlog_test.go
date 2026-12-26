package main

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestRequestLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "node-goapp.log")
	// Opening the file a second time must append, as after a container restart.
	for _, urls := range [][]string{{"/", "/livez", "/about?a=b%0Ac"}, {"/readyz", "/missing"}} {
		f, err := openRequestLog(path)
		if err != nil {
			t.Fatal(err)
		}
		h := logRequests(newServer("dev").routes(), f)
		for _, u := range urls {
			get(h, u)
		}
		postNote(h, "hi", "https://evil.example")
		f.Close()
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const ts = `\d{4}-\d\d-\d\d \d\d:\d\d `
	want := regexp.MustCompile(`^` + ts + `/\n` + ts + `/about\?a=b%0Ac\n` + ts + `/notes\n` + ts + `/missing\n` + ts + `/notes\n$`)
	if !want.Match(got) {
		t.Errorf("unexpected log:\n%s", got)
	}
}
