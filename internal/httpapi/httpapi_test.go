package httpapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoutes(t *testing.T) {
	tests := []struct {
		name, method, path string
		status             int
	}{
		{"health", http.MethodGet, "/healthz", http.StatusOK},
		{"health does not accept POST", http.MethodPost, "/healthz", http.StatusMethodNotAllowed},
		{"unknown path", http.MethodGet, "/nope", http.StatusNotFound},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			New(slog.New(slog.DiscardHandler), "abc123", Webhook{}).ServeHTTP(response, httptest.NewRequest(test.method, test.path, nil))
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d", response.Code, test.status)
			}
		})
	}
}

func TestHealthReportsTheDeployedVersion(t *testing.T) {
	response := httptest.NewRecorder()
	New(slog.New(slog.DiscardHandler), "abc123", Webhook{}).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	var body map[string]string
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["version"] != "abc123" {
		t.Fatalf("version = %q, want abc123", body["version"])
	}
}

func TestRequestLogHasStatusAndNoSecrets(t *testing.T) {
	var logs bytes.Buffer
	request := httptest.NewRequest(http.MethodPost, "/nope?token=query-secret", strings.NewReader("body-secret"))
	request.Header.Set("X-Razorpay-Signature", "header-secret")
	response := httptest.NewRecorder()
	New(slog.New(slog.NewJSONHandler(&logs, nil)), "abc123", Webhook{}).ServeHTTP(response, request)

	var line map[string]any
	if err := json.Unmarshal(logs.Bytes(), &line); err != nil {
		t.Fatalf("want one JSON log line, got %q", logs.String())
	}
	if line["status"] != float64(http.StatusNotFound) {
		t.Errorf("logged status = %v, want 404", line["status"])
	}
	if line["request_id"] != response.Header().Get("X-Request-Id") {
		t.Error("logged request ID does not match the response header")
	}
	if strings.Contains(logs.String(), "secret") {
		t.Errorf("log contains a secret: %s", logs.String())
	}
}
