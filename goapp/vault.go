package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// vaultClient reads this environment's secret from HashiCorp Vault. It holds no
// credential of its own: it signs in with the pod's short-lived Kubernetes token.
type vaultClient struct {
	addr      string // for example https://vault.example.com
	role      string // Vault role, which allows one service account to read one secret
	path      string // API path of the secret, for example secret/data/dev
	tokenFile string // projected service account token, replaced by the kubelet before it expires
	http      *http.Client
}

type dbSecret struct {
	User string `json:"db_user"`
	Pass string `json:"db_pass"`
}

func newVaultClient(addr, env, tokenFile string) *vaultClient {
	return &vaultClient{
		addr:      strings.TrimSuffix(addr, "/"),
		role:      "go-" + env,
		path:      "secret/data/" + env,
		tokenFile: tokenFile,
		http:      &http.Client{Timeout: 4 * time.Second, Transport: traceCalls(http.DefaultTransport)},
	}
}

// read signs in and fetches the secret. Nothing is kept: the Vault token lives for
// a minute, and a value changed in Vault is seen by the next call.
func (v *vaultClient) read(ctx context.Context) (dbSecret, error) {
	jwt, err := os.ReadFile(v.tokenFile)
	if err != nil {
		return dbSecret{}, err
	}
	body, err := json.Marshal(map[string]string{"role": v.role, "jwt": strings.TrimSpace(string(jwt))})
	if err != nil {
		return dbSecret{}, err
	}
	var login struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	if err := v.call(ctx, http.MethodPost, "auth/jwt/login", "", body, &login); err != nil {
		return dbSecret{}, fmt.Errorf("sign in as %s: %w", v.role, err)
	}
	var secret struct {
		Data struct {
			Data dbSecret `json:"data"`
		} `json:"data"`
	}
	if err := v.call(ctx, http.MethodGet, v.path, login.Auth.ClientToken, nil, &secret); err != nil {
		return dbSecret{}, fmt.Errorf("read %s: %w", v.path, err)
	}
	if secret.Data.Data.User == "" || secret.Data.Data.Pass == "" {
		return dbSecret{}, errors.New(v.path + " has no db_user or no db_pass")
	}
	return secret.Data.Data, nil
}

// call sends one API request. Its errors never contain a token or a secret.
func (v *vaultClient) call(ctx context.Context, method, path, token string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, v.addr+"/v1/"+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	resp, err := v.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Errors []string `json:"errors"`
		}
		json.Unmarshal(data, &e) // the status alone is enough if this fails
		return fmt.Errorf("%s: %s", resp.Status, strings.Join(e.Errors, "; "))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return errors.New("unexpected answer from Vault")
	}
	return nil
}

type secretsData struct {
	Env    string
	Secret dbSecret
	Error  string
}

// secrets shows the values in plain text. That is the point of this demo page:
// a real app must never do it.
func (s *server) secrets(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	data := secretsData{Env: s.env}
	if s.vault == nil {
		data.Error = "Vault is not set up for this installation."
		s.render(w, r, http.StatusNotFound, "secrets", "Secrets", data)
		return
	}
	secret, err := s.vault.read(r.Context())
	if err != nil {
		log.Printf("vault: %v (trace %s)", err, traceID(r.Context()))
		data.Error = "Could not read the secrets from Vault. The reason is in the log."
		s.render(w, r, http.StatusBadGateway, "secrets", "Secrets", data)
		return
	}
	data.Secret = secret
	s.render(w, r, http.StatusOK, "secrets", "Secrets", data)
}
