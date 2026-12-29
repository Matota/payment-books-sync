// Package reviewpage shows finance staff what is not in Zoho Books, and lets
// them replay it or finish it by hand.
package reviewpage

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Matota/payment-books-sync/internal/signin"
	"github.com/Matota/payment-books-sync/internal/store"
	"github.com/Matota/payment-books-sync/internal/zoho"
)

const (
	maxItems     = 200
	maxDecisions = 20
	maxNote      = 500
)

type Page struct {
	Store     *store.Store
	SignIn    *signin.SignIn
	PublicURL string
	Logger    *slog.Logger
	// Replayed is called after an item was queued again.
	Replayed func()
}

//go:embed page.html
var pageText string

var india = time.FixedZone("IST", 5*3600+1800)

var page = template.Must(template.New("page").Funcs(template.FuncMap{
	"rupees": func(paise int64) string { return "₹" + zoho.Paise(paise).String() },
	"when":   func(t time.Time) string { return t.In(india).Format("2 Jan, 15:04") },
	"kind": func(id string) string {
		if strings.HasPrefix(id, "rfnd_") {
			return "Refund"
		}
		return "Payment"
	},
}).Parse(pageText))

// Routes adds the pages to the server.
func (p Page) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/review", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /signin", p.SignIn.Start)
	mux.HandleFunc("GET /signin/callback", p.SignIn.Finish)
	mux.HandleFunc("GET /review", p.show)

	// Refuses forms that another website submits in a signed-in browser.
	sameSite := http.NewCrossOriginProtection()
	if err := sameSite.AddTrustedOrigin(p.PublicURL); err != nil {
		p.Logger.Warn("PUBLIC_URL is not a plain address", "error", err)
	}
	mux.Handle("POST /signout", sameSite.Handler(http.HandlerFunc(p.SignIn.Out)))
	mux.Handle("POST /review/replay", sameSite.Handler(p.decide(func(r *http.Request, id, person string) error {
		if err := p.Store.Replay(r.Context(), id, person); err != nil {
			return err
		}
		p.Replayed()
		return nil
	})))
	mux.Handle("POST /review/by-hand", sameSite.Handler(p.decide(func(r *http.Request, id, person string) error {
		note := strings.TrimSpace(r.PostFormValue("note"))
		if note == "" || utf8.RuneCountInString(note) > maxNote {
			return errNote
		}
		return p.Store.FinishByHand(r.Context(), id, person, note)
	})))
}

var errNote = errors.New("please write a short note about what you did in Zoho Books")

type content struct {
	Nonce     string
	Person    *signin.Person
	Review    []store.Item
	Waiting   []store.Item
	Decisions []store.Decision
	Max       int
}

func (p Page) show(w http.ResponseWriter, r *http.Request) {
	data := content{Nonce: rand.Text(), Max: maxItems}
	if person, ok := p.SignIn.Person(r); ok {
		data.Person = &person
		var errs [3]error
		data.Review, errs[0] = p.Store.Items(r.Context(), maxItems, store.Review)
		data.Waiting, errs[1] = p.Store.Items(r.Context(), maxItems, store.Waiting)
		data.Decisions, errs[2] = p.Store.Decisions(r.Context(), maxDecisions)
		if err := errors.Join(errs[:]...); err != nil {
			p.Logger.Error("review page failed", "error", err)
			signin.Message(w, http.StatusInternalServerError, "The list could not be loaded. Please try again.")
			return
		}
	}
	var body bytes.Buffer
	if err := page.Execute(&body, data); err != nil {
		p.Logger.Error("review page failed", "error", err)
		signin.Message(w, http.StatusInternalServerError, "The list could not be shown. Please try again.")
		return
	}
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("Referrer-Policy", "same-origin")
	header.Set("Content-Security-Policy", "default-src 'none'; style-src 'nonce-"+data.Nonce+"'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	_, _ = w.Write(body.Bytes())
}

// decide checks the role, runs one decision and goes back to the list.
func (p Page) decide(do func(r *http.Request, id, person string) error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		person, ok := p.SignIn.Person(r)
		if !ok {
			signin.Message(w, http.StatusUnauthorized, "Please sign in first.")
			return
		}
		if !person.CanDecide {
			signin.Message(w, http.StatusForbidden, "You can look at this list, but only finance staff can change it.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 10_000)
		id := r.PostFormValue("id")
		switch err := do(r, id, person.Email); {
		case errors.Is(err, errNote):
			signin.Message(w, http.StatusBadRequest, "Please write a note of up to 500 characters about what you did in Zoho Books.")
		case errors.Is(err, store.ErrCannotDecide):
			signin.Message(w, http.StatusConflict, "Somebody has already finished this item, or it does not exist.")
		case err != nil:
			p.Logger.Error("decision not saved", "id", id, "error", err)
			signin.Message(w, http.StatusInternalServerError, "This could not be saved. Please try again.")
		default:
			http.Redirect(w, r, "/review", http.StatusSeeOther)
		}
	})
}
