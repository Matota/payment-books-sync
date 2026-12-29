package signin

import (
	"html/template"
	"net/http"
)

var messagePage = template.Must(template.New("message").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>Payment review</title>
<p>{{.}}</p><p><a href="/review">Back to payment review</a></p></html>
`))

// Message answers with a short page.
func Message(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
	w.WriteHeader(status)
	_ = messagePage.Execute(w, message)
}
