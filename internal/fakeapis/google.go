package fakeapis

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"math/big"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	GoogleID     = "local-google-client"
	GoogleSecret = "local-google-secret"
	FinanceEmail = "finance@example.com"
	ViewerEmail  = "viewer@example.com"
)

// Google imitates Google sign-in, and lets you pick who you are.
type Google struct {
	// Issuer is how the service reaches it. Browser is how a browser does.
	Issuer, Browser string
	// Unverified makes it say that email addresses are not verified.
	Unverified bool

	key   *rsa.PrivateKey
	mu    sync.Mutex
	codes map[string]url.Values
}

func NewGoogle(issuer, browser string) *Google {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return &Google{Issuer: issuer, Browser: browser, key: key, codes: map[string]url.Values{}}
}

var choose = template.Must(template.New("choose").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Pretend Google sign-in</title>
<h1>Pretend Google sign-in</h1><p>For local use. Who are you?</p>
{{range .}}<p><a href="{{.Link}}">{{.Email}}</a></p>{{end}}</html>`))

func (g *Google) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, map[string]any{
			"issuer": g.Issuer, "authorization_endpoint": g.Browser + "/google/authorize",
			"token_endpoint": g.Issuer + "/google/token", "jwks_uri": g.Issuer + "/google/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	})
	mux.HandleFunc("GET /google/keys", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, map[string]any{"keys": []any{map[string]string{
			"kty": "RSA", "alg": "RS256", "use": "sig", "kid": "local",
			"n": encode(g.key.N.Bytes()), "e": encode(big.NewInt(int64(g.key.E)).Bytes()),
		}}})
	})
	mux.HandleFunc("GET /google/authorize", g.authorize)
	mux.HandleFunc("POST /google/token", g.token)
}

func (g *Google) authorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	email := query.Get("as")
	if email == "" {
		type person struct{ Email, Link string }
		var people []person
		for _, email := range []string{FinanceEmail, ViewerEmail, "stranger@example.com"} {
			query.Set("as", email)
			people = append(people, person{email, "/google/authorize?" + query.Encode()})
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = choose.Execute(w, people)
		return
	}
	code := rand.Text()
	g.mu.Lock()
	g.codes[code] = query
	g.mu.Unlock()
	http.Redirect(w, r, query.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {query.Get("state")}}.Encode(), http.StatusSeeOther)
}

func (g *Google) token(w http.ResponseWriter, r *http.Request) {
	id, secret, basic := r.BasicAuth()
	if !basic {
		id, secret = r.PostFormValue("client_id"), r.PostFormValue("client_secret")
	}
	g.mu.Lock()
	asked, known := g.codes[r.PostFormValue("code")]
	delete(g.codes, r.PostFormValue("code"))
	g.mu.Unlock()
	challenge := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if id != GoogleID || secret != GoogleSecret || !known || asked.Get("code_challenge") != encode(challenge[:]) ||
		asked.Get("redirect_uri") != r.PostFormValue("redirect_uri") {
		reply(w, 400, map[string]string{"error": "invalid_grant"})
		return
	}
	now := time.Now()
	claims, _ := json.Marshal(map[string]any{
		"iss": g.Issuer, "aud": GoogleID, "sub": asked.Get("as"), "email": asked.Get("as"), "email_verified": !g.Unverified,
		"nonce": asked.Get("nonce"), "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	})
	unsigned := encode([]byte(`{"alg":"RS256","kid":"local"}`)) + "." + encode(claims)
	sum := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, g.key, crypto.SHA256, sum[:])
	if err != nil {
		http.Error(w, fmt.Sprint(err), 500)
		return
	}
	reply(w, 200, map[string]any{
		"access_token": "local", "token_type": "Bearer", "expires_in": 3600, "id_token": unsigned + "." + encode(signature),
	})
}

func encode(data []byte) string { return base64.RawURLEncoding.EncodeToString(data) }
