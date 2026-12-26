package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeVault accepts only the dev role with the token "pod-jwt".
func fakeVault(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/auth/jwt/login", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]string
		json.NewDecoder(r.Body).Decode(&in)
		if in["role"] != "go-dev" || in["jwt"] != "pod-jwt" {
			http.Error(w, `{"errors":["denied"]}`, http.StatusForbidden)
			return
		}
		w.Write([]byte(`{"auth":{"client_token":"t1"}}`))
	})
	mux.HandleFunc("GET /v1/secret/data/dev", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Vault-Token") != "t1" {
			http.Error(w, `{"errors":["denied"]}`, http.StatusForbidden)
			return
		}
		w.Write([]byte(`{"data":{"data":{"db_user":"dev_user","db_pass":"dev-<x>"}}}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestSecrets(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("pod-jwt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	addr := fakeVault(t).URL
	tests := []struct {
		name  string
		env   string
		vault *vaultClient
		code  int
		want  []string
	}{
		{"read", "dev", newVaultClient(addr+"/", "dev", token), 200, []string{"dev_user", "dev-&lt;x&gt;"}},
		{"role refused", "prod", newVaultClient(addr, "prod", token), 502, []string{"Could not read"}},
		{"no token file", "dev", newVaultClient(addr, "dev", token+"x"), 502, []string{"Could not read"}},
		{"not set up", "dev", nil, 404, []string{"not set up"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newServer(tt.env)
			s.vault = tt.vault
			w := get(s.routes(), "/secrets")
			if w.Code != tt.code {
				t.Errorf("code = %d, want %d", w.Code, tt.code)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Error("the page may be cached")
			}
			for _, want := range tt.want {
				if !strings.Contains(w.Body.String(), want) {
					t.Errorf("body does not contain %q", want)
				}
			}
		})
	}
}

func TestEnvironment(t *testing.T) {
	for env, want := range map[string]bool{"dev": true, "uat": true, "prod": true, "": false, "test": false, "../prod": false} {
		if got := validEnv(env); got != want {
			t.Errorf("validEnv(%q) = %v, want %v", env, got, want)
		}
	}
	if !strings.Contains(get(newServer("uat").routes(), "/").Body.String(), `class="env">uat<`) {
		t.Error("the page does not show the environment")
	}
}
