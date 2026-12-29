package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Matota/payment-books-sync/internal/compare"
	"github.com/Matota/payment-books-sync/internal/fakeapis"
	"github.com/Matota/payment-books-sync/internal/signin"
	"github.com/Matota/payment-books-sync/internal/store"
)

const site = "http://review.test"

func (s *system) withGoogle(t *testing.T) *fakeapis.Google {
	t.Helper()
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	google := fakeapis.NewGoogle(server.URL, server.URL)
	google.Routes(mux)
	s.settings.SignIn = signin.Settings{
		Issuer: server.URL, ClientID: fakeapis.GoogleID, ClientSecret: fakeapis.GoogleSecret, PublicURL: site,
		SessionKey: strings.Repeat("k", 32), Viewers: []string{fakeapis.ViewerEmail}, Finance: []string{fakeapis.FinanceEmail},
	}
	return google
}

// browser reaches the server at address under the name in site.
type browser struct {
	*http.Client
	t *testing.T
}

func newBrowser(t *testing.T, address string) browser {
	jar, err := cookiejar.New(nil)
	must(t, err)
	transport := &http.Transport{DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
		if target == "review.test:80" {
			target = strings.TrimPrefix(address, "http://")
		}
		return new(net.Dialer).DialContext(ctx, network, target)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return browser{&http.Client{Jar: jar, Transport: transport}, t}
}

func (b browser) do(request *http.Request) (int, string) {
	b.t.Helper()
	response, err := b.Do(request)
	must(b.t, err)
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	must(b.t, err)
	return response.StatusCode, string(body)
}

func (b browser) get(address string) (int, string) {
	b.t.Helper()
	request, err := http.NewRequest(http.MethodGet, address, nil)
	must(b.t, err)
	return b.do(request)
}

// submit posts a form the way a browser does from a page on origin.
func (b browser) submit(origin, path string, form url.Values) (int, string) {
	b.t.Helper()
	request, err := http.NewRequest(http.MethodPost, site+path, strings.NewReader(form.Encode()))
	must(b.t, err)
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", origin)
	return b.do(request)
}

// signIn picks a person on the pretend Google page.
func (b browser) signIn(email string) (int, string) {
	b.t.Helper()
	response, err := b.Get(site + "/signin")
	must(b.t, err)
	response.Body.Close()
	return b.get(response.Request.URL.String() + "&as=" + url.QueryEscape(email))
}

func TestReviewPageRoles(t *testing.T) {
	system, fake := newBooks(t)
	google := system.withGoogle(t)
	address, _ := start(t, system.settings)
	deliver(t, address, paymentEvent(1, 500)) // no such order
	deliver(t, address, paymentEvent(2, 450))
	system.waitFor(t, 2, "status = 'review'")

	replay, byHand := url.Values{"id": {"pay_1"}}, url.Values{"id": {"pay_2"}, "note": {"Receipt <b>R-7</b>"}}

	nobody := newBrowser(t, address)
	if _, body := nobody.get(site + "/"); strings.Contains(body, "pay_1") || !strings.Contains(body, "Sign in with Google") {
		t.Errorf("without signing in the page shows: %s", body)
	}
	if status, _ := nobody.submit(site, "/review/replay", replay); status != http.StatusUnauthorized {
		t.Errorf("replay without signing in: status %d, want 401", status)
	}
	if status, _ := nobody.signIn("stranger@example.com"); status != http.StatusForbidden {
		t.Errorf("stranger: status %d, want 403", status)
	}
	google.Unverified = true
	if status, _ := nobody.signIn(fakeapis.FinanceEmail); status != http.StatusBadGateway {
		t.Errorf("unverified address: status %d, want 502", status)
	}
	google.Unverified = false

	viewer := newBrowser(t, address)
	if _, body := viewer.signIn(fakeapis.ViewerEmail); !strings.Contains(body, "pay_1") || !strings.Contains(body, "₹450.00") || strings.Contains(body, "/review/replay") {
		t.Errorf("viewer sees: %s", body)
	}
	for path, form := range map[string]url.Values{"/review/replay": replay, "/review/by-hand": byHand} {
		if status, _ := viewer.submit(site, path, form); status != http.StatusForbidden {
			t.Errorf("viewer posts to %s: status %d, want 403", path, status)
		}
	}

	finance := newBrowser(t, address)
	if _, body := finance.signIn(fakeapis.FinanceEmail); !strings.Contains(body, "/review/replay") {
		t.Errorf("finance sees no buttons: %s", body)
	}
	if status, _ := finance.submit("https://evil.example", "/review/replay", replay); status != http.StatusForbidden {
		t.Errorf("form from another site: status %d, want 403", status)
	}
	if status, _ := finance.submit(site, "/review/by-hand", url.Values{"id": {"pay_2"}, "note": {" "}}); status != http.StatusBadRequest {
		t.Errorf("by hand without a note: status %d, want 400", status)
	}
	system.waitFor(t, 2, "status = 'review'") // nothing above changed anything

	fake.AddInvoice("INV-1", "order_1", 500_00)
	if status, _ := finance.submit(site, "/review/replay", replay); status != http.StatusOK {
		t.Errorf("replay: status %d, want 200", status)
	}
	system.waitFor(t, 1, "status = 'recorded' AND razorpay_id = 'pay_1'")
	_, body := finance.submit(site, "/review/by-hand", byHand)
	if !strings.Contains(body, "Receipt &lt;b&gt;R-7&lt;/b&gt;") || !strings.Contains(body, "Nothing needs a decision") {
		t.Errorf("after both decisions the page shows: %s", body)
	}
	for _, form := range []url.Values{byHand, {"id": {"pay_1"}, "note": {"again"}}, {"id": {"unknown"}, "note": {"x"}}} {
		if status, _ := finance.submit(site, "/review/by-hand", form); status != http.StatusConflict {
			t.Errorf("by hand for finished %s: status %d, want 409", form.Get("id"), status)
		}
	}

	// A refund of a payment that was finished by hand needs a person too.
	deliver(t, address, refundEvent(2, 100))
	system.waitFor(t, 1, "status = 'review' AND razorpay_id = 'rfnd_2' AND reason LIKE '%finished by hand%'")

	if _, body := finance.submit(site, "/signout", nil); strings.Contains(body, "rfnd_2") {
		t.Error("signed out, but the list is still shown")
	}
}

func TestSignInRefusesWhatItDidNotStart(t *testing.T) {
	system := newSystem(t)
	system.withGoogle(t)
	address, stop := start(t, system.settings)

	// Somebody else's finished Google sign-in, opened in this browser.
	other := newBrowser(t, address)
	other.CheckRedirect = func(request *http.Request, _ []*http.Request) error {
		if request.URL.Path == "/signin/callback" {
			return http.ErrUseLastResponse
		}
		return nil
	}
	response, err := other.Get(site + "/signin")
	must(t, err)
	response.Body.Close()
	response, err = other.Get(response.Request.URL.String() + "&as=" + fakeapis.FinanceEmail)
	must(t, err)
	response.Body.Close()
	callback := response.Header.Get("Location")
	victim := newBrowser(t, address)
	if status, _ := victim.get(callback); status != http.StatusBadRequest {
		t.Errorf("callback in another browser: status %d, want 400", status)
	}

	// The cookie of a started sign-in is signed too, but is not a session.
	started, _ := url.Parse(site)
	cookies := other.Jar.Cookies(started)
	if len(cookies) != 1 || cookies[0].Name != "signin" {
		t.Fatalf("cookies = %v, want only signin", cookies)
	}
	victim.Jar.SetCookies(started, []*http.Cookie{{Name: "session", Value: cookies[0].Value}})
	if _, body := victim.get(site + "/review"); !strings.Contains(body, "Sign in with Google") {
		t.Error("the sign-in cookie was accepted as a session")
	}

	finance := newBrowser(t, address)
	finance.signIn(fakeapis.FinanceEmail)
	session := finance.Jar.Cookies(started)[0]
	victim.Jar.SetCookies(started, []*http.Cookie{{Name: "session", Value: "x" + session.Value}})
	if _, body := victim.get(site + "/review"); !strings.Contains(body, "Sign in with Google") {
		t.Error("a changed session was accepted")
	}

	// Taking somebody off the list ends their open session.
	stop()
	system.settings.SignIn.Finance = nil
	address, _ = start(t, system.settings)
	former := newBrowser(t, address)
	former.Jar.SetCookies(started, []*http.Cookie{session})
	if _, body := former.get(site + "/review"); !strings.Contains(body, "Sign in with Google") {
		t.Error("somebody who was taken off the list is still signed in")
	}
}

func TestNightlyComparisonAddsWhatNeverArrived(t *testing.T) {
	system, fake := newBooks(t)
	address, _ := start(t, system.settings)
	created := time.Now().Add(time.Hour).Unix() // after the installation
	payment := func(id, order string, at int64, captured bool) {
		fake.AddRecord("payment", map[string]any{
			"id": id, "order_id": order, "amount": 500_00, "currency": "INR", "captured": captured, "created_at": at,
		})
	}
	refund := func(id, paymentID, status string) {
		fake.AddRecord("refund", map[string]any{
			"id": id, "payment_id": paymentID, "amount": 100_00, "currency": "INR", "status": status, "created_at": created,
		})
	}
	const lost = 150 // more than one page
	fake.AddInvoice("INV-1", "order_1", 500_00)
	deliver(t, address, paymentEvent(1, 500))
	payment("pay_1", "order_1", created, true)
	for number := range lost {
		id := string(rune('a'+number/26)) + string(rune('a'+number%26))
		fake.AddInvoice("INV-"+id, "order_"+id, 500_00)
		payment("pay_"+id, "order_"+id, created, true)
	}
	payment("pay_old", "", time.Now().Add(-time.Hour).Unix(), true) // before the installation
	payment("pay_failed", "", created, false)
	refund("rfnd_1", "pay_1", "processed")
	refund("rfnd_pending", "pay_1", "pending")
	refund("rfnd_uncaptured", "pay_failed", "processed")
	system.waitFor(t, 1, "status = 'recorded'")

	events, err := store.Open(t.Context(), system.settings.DatabaseURL)
	must(t, err)
	defer events.Close()
	comparison := compare.Comparison{
		Store: events, Razorpay: system.settings.Razorpay, Logger: slog.New(slog.DiscardHandler), Found: func() {},
	}
	tomorrow := time.Now().In(time.FixedZone("IST", 19800)).AddDate(0, 0, 1)
	at := func(hour int) time.Time {
		return time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), hour, 30, 0, 0, tomorrow.Location())
	}
	ifDue := func(now time.Time, want bool) {
		t.Helper()
		if ran, err := comparison.IfDue(t.Context(), now); err != nil || ran != want {
			t.Fatalf("at %s: ran = %t, error %v, want %t", now, ran, err, want)
		}
	}
	ifDue(at(1), false)

	broken := comparison
	broken.Razorpay.KeySecret = "wrong"
	if _, err := broken.IfDue(t.Context(), at(3)); err == nil {
		t.Fatal("a refused list was not reported")
	}
	ifDue(at(3), true) // the failed try did not use up the night
	ifDue(at(4), false)
	system.waitFor(t, 1+lost, "status = 'recorded'")
	system.waitFor(t, 1, "status = 'review' AND razorpay_id = 'rfnd_1'")
	system.waitUntilQueueIsEmpty(t)
	system.waitFor(t, lost+2, "true")

	// The webhook arrives after all.
	late := paymentEvent(1, 500)
	late.id, late.body = "evt_late", strings.NewReplacer("pay_1", "pay_aa", "order_1", "order_aa").Replace(late.body)
	deliver(t, address, late)
	system.waitUntilQueueIsEmpty(t)
	if got := len(fake.Payments()); got != 1+lost {
		t.Errorf("%d payments in the books, want %d", got, 1+lost)
	}
}

func TestNightlyComparisonReportsPaymentsEvenIfRefundsFail(t *testing.T) {
	system, fake := newBooks(t)
	created := time.Now().Add(time.Hour).Unix()
	fake.AddRecord("payment", map[string]any{"id": "pay_1", "amount": 100, "currency": "INR", "captured": true, "created_at": created})
	fake.AddRecord("refund", map[string]any{"id": "rfnd_1", "payment_id": "pay_1", "amount": 100, "status": "processed", "created_at": created})
	events, err := store.Open(t.Context(), system.settings.DatabaseURL)
	must(t, err)
	defer events.Close()
	must(t, exec(t.Context(), system.db, "ALTER TABLE webhook_events ADD CHECK (event_type <> 'refund.processed')"))

	found := 0
	comparison := compare.Comparison{
		Store: events, Razorpay: system.settings.Razorpay, Logger: slog.New(slog.DiscardHandler), Found: func() { found++ },
	}
	if _, err := comparison.IfDue(t.Context(), time.Now().Add(48*time.Hour).Truncate(24*time.Hour)); err == nil {
		t.Fatal("the failed refund was not reported")
	}
	if found != 1 {
		t.Errorf("the stored payment was reported %d times, want 1", found)
	}
}
