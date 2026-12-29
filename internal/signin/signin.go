// Package signin lets people sign in with Google and gives them a role.
package signin

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	sessionCookie = "session"
	attemptCookie = "signin"
	sessionLength = 8 * time.Hour // a working day
	attemptLength = 10 * time.Minute
)

type Settings struct {
	Issuer       string // https://accounts.google.com
	ClientID     string
	ClientSecret string
	PublicURL    string // where people open the service, without a slash at the end
	SessionKey   string // signs the cookies
	Viewers      []string
	Finance      []string
}

// Person is somebody who has signed in and may at least look.
type Person struct {
	Email string
	// CanDecide is true for finance staff.
	CanDecide bool
}

type SignIn struct {
	settings Settings
	logger   *slog.Logger

	provider atomic.Pointer[oidc.Provider] // empty until Google first answers
}

func New(settings Settings, logger *slog.Logger) *SignIn {
	return &SignIn{settings: settings, logger: logger}
}

type session struct {
	Email string `json:"email"`
}

// Person returns who sent the request. The role is looked up every time, so
// taking somebody off the list works on their open session too.
func (s *SignIn) Person(r *http.Request) (Person, bool) {
	var current session
	if !s.open(r, sessionCookie, &current) {
		return Person{}, false
	}
	return s.person(current.Email)
}

func (s *SignIn) person(email string) (Person, bool) {
	listed := func(people []string) bool {
		return slices.ContainsFunc(people, func(person string) bool { return strings.EqualFold(person, email) })
	}
	if listed(s.settings.Finance) {
		return Person{Email: email, CanDecide: true}, true
	}
	return Person{Email: email}, listed(s.settings.Viewers)
}

// attempt ties the reply from Google to the browser that started signing in.
type attempt struct {
	State    string `json:"state"`
	Nonce    string `json:"nonce"`
	Verifier string `json:"verifier"`
}

// Start sends the browser to Google.
func (s *SignIn) Start(w http.ResponseWriter, r *http.Request) {
	config, _, err := s.google(r.Context())
	if err != nil {
		s.fail(w, http.StatusBadGateway, "Google cannot be reached. Please try again.", err)
		return
	}
	started := attempt{State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier()}
	s.seal(w, attemptCookie, started, attemptLength)
	http.Redirect(w, r, config.AuthCodeURL(started.State, oidc.Nonce(started.Nonce),
		oauth2.S256ChallengeOption(started.Verifier), oauth2.SetAuthURLParam("prompt", "select_account")), http.StatusSeeOther)
}

// Finish handles the browser coming back from Google.
func (s *SignIn) Finish(w http.ResponseWriter, r *http.Request) {
	var started attempt
	known := s.open(r, attemptCookie, &started)
	s.clear(w, attemptCookie)
	if !known || subtle.ConstantTimeCompare([]byte(started.State), []byte(r.URL.Query().Get("state"))) != 1 {
		s.fail(w, http.StatusBadRequest, "This sign-in has expired. Please start again.", nil)
		return
	}
	if r.URL.Query().Get("code") == "" {
		s.fail(w, http.StatusBadRequest, "Google did not sign you in. Please start again.", nil)
		return
	}
	email, err := s.email(r.Context(), started, r.URL.Query().Get("code"))
	if err != nil {
		s.fail(w, http.StatusBadGateway, "Google's answer could not be checked. Please start again.", err)
		return
	}
	if _, ok := s.person(email); !ok {
		s.fail(w, http.StatusForbidden, "Your account has no access to this page. Ask the person who runs it to add you.", nil)
		return
	}
	s.seal(w, sessionCookie, session{Email: email}, sessionLength)
	http.Redirect(w, r, "/review", http.StatusSeeOther)
}

// Out ends the session in this browser.
func (s *SignIn) Out(w http.ResponseWriter, r *http.Request) {
	s.clear(w, sessionCookie)
	http.Redirect(w, r, "/review", http.StatusSeeOther)
}

func (s *SignIn) email(ctx context.Context, started attempt, code string) (string, error) {
	config, provider, err := s.google(ctx)
	if err != nil {
		return "", err
	}
	token, err := config.Exchange(ctx, code, oauth2.VerifierOption(started.Verifier))
	if err != nil {
		return "", fmt.Errorf("exchange code: %w", err)
	}
	raw, _ := token.Extra("id_token").(string)
	verified, err := provider.Verifier(&oidc.Config{ClientID: s.settings.ClientID}).Verify(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("check ID token: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(verified.Nonce), []byte(started.Nonce)) != 1 {
		return "", fmt.Errorf("check ID token: wrong nonce")
	}
	var claims struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
	}
	if err := verified.Claims(&claims); err != nil {
		return "", fmt.Errorf("read ID token: %w", err)
	}
	if claims.Email == "" || !claims.Verified {
		return "", fmt.Errorf("read ID token: the email address is not verified")
	}
	return claims.Email, nil
}

// google reads Google's addresses and keys on first use, so that the service
// can start and record payments even if Google is down.
func (s *SignIn) google(ctx context.Context) (*oauth2.Config, *oidc.Provider, error) {
	provider := s.provider.Load()
	if provider == nil {
		// The provider keeps its context for later key updates, so it must
		// outlive this request.
		client := &http.Client{Timeout: 5 * time.Second}
		var err error
		provider, err = oidc.NewProvider(oidc.ClientContext(context.WithoutCancel(ctx), client), s.settings.Issuer)
		if err != nil {
			return nil, nil, fmt.Errorf("read sign-in settings: %w", err)
		}
		s.provider.Store(provider)
	}
	return &oauth2.Config{
		ClientID: s.settings.ClientID, ClientSecret: s.settings.ClientSecret,
		Endpoint: provider.Endpoint(), RedirectURL: s.settings.PublicURL + "/signin/callback",
		Scopes: []string{oidc.ScopeOpenID, "email"},
	}, provider, nil
}

// sealed is what a cookie holds: readable, but not changeable without the key.
type sealed struct {
	Name    string          `json:"name"` // so one cookie cannot be used as another
	Expires int64           `json:"expires"`
	Value   json.RawMessage `json:"value"`
}

func (s *SignIn) seal(w http.ResponseWriter, name string, value any, length time.Duration) {
	inner, _ := json.Marshal(value) // these types cannot fail
	body, _ := json.Marshal(sealed{Name: name, Expires: time.Now().Add(length).Unix(), Value: inner})
	text := base64.RawURLEncoding.EncodeToString(body)
	http.SetCookie(w, s.cookie(name, text+"."+s.sign(text), int(length.Seconds())))
}

func (s *SignIn) open(r *http.Request, name string, value any) bool {
	cookie, err := r.Cookie(name)
	if err != nil {
		return false
	}
	text, signature, _ := strings.Cut(cookie.Value, ".")
	if !hmac.Equal([]byte(signature), []byte(s.sign(text))) {
		return false
	}
	body, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil {
		return false
	}
	var content sealed
	if json.Unmarshal(body, &content) != nil || content.Name != name || time.Now().Unix() >= content.Expires {
		return false
	}
	return json.Unmarshal(content.Value, value) == nil
}

func (s *SignIn) sign(text string) string {
	mac := hmac.New(sha256.New, []byte(s.settings.SessionKey))
	mac.Write([]byte(text))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *SignIn) clear(w http.ResponseWriter, name string) {
	http.SetCookie(w, s.cookie(name, "", -1))
}

func (s *SignIn) cookie(name, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: strings.HasPrefix(s.settings.PublicURL, "https://"),
		// Lax, because Google sends the browser back to us with a link.
		SameSite: http.SameSiteLaxMode,
	}
}

func (s *SignIn) fail(w http.ResponseWriter, status int, message string, err error) {
	if err != nil {
		s.logger.Warn("sign-in failed", "error", err) // not an error: anybody can cause it
	}
	Message(w, status, message)
}
