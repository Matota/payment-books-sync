// Package config reads the service's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Matota/payment-books-sync/internal/razorpay"
	"github.com/Matota/payment-books-sync/internal/signin"
	"github.com/Matota/payment-books-sync/internal/zoho"
)

type Config struct {
	Port        string
	DatabaseURL string
	QueueURL    string
	// WebhookSecrets holds the current secret, and the previous one while it is being changed.
	WebhookSecrets []string

	Razorpay           razorpay.Client
	Zoho               zoho.Settings
	SignIn             signin.Settings
	ZohoCallsPerMinute int
	// Workers is how many events are handled at once. Zoho's free plan allows five calls at a time.
	Workers int
	// RetryDelay is the wait after a first failure. Each further wait is four times longer.
	RetryDelay time.Duration
	// QueueWait is how long a worker waits at the queue. The service cannot stop sooner.
	QueueWait time.Duration
}

// Port returns the port to listen on.
func Port() string {
	if port := os.Getenv("PORT"); port != "" {
		return port
	}
	return "8080"
}

// Load returns the settings, or one error that names everything missing.
func Load() (Config, error) {
	var problems []error
	required := func(name string) string {
		value := os.Getenv(name)
		if value == "" {
			problems = append(problems, fmt.Errorf("%s is not set", name))
		}
		return value
	}
	optional := func(name, otherwise string) string {
		if value := os.Getenv(name); value != "" {
			return value
		}
		return otherwise
	}

	config := Config{
		Port:        Port(),
		DatabaseURL: required("DATABASE_URL"),
		QueueURL:    required("QUEUE_URL"),
		Workers:     3,
		RetryDelay:  30 * time.Second,
		QueueWait:   5 * time.Second,
	}
	config.WebhookSecrets = list("RAZORPAY_WEBHOOK_SECRETS")
	if len(config.WebhookSecrets) == 0 {
		problems = append(problems, errors.New("RAZORPAY_WEBHOOK_SECRETS is not set"))
	}
	config.Razorpay = razorpay.Client{
		URL:       optional("RAZORPAY_API_URL", "https://api.razorpay.com"),
		KeyID:     required("RAZORPAY_KEY_ID"),
		KeySecret: required("RAZORPAY_KEY_SECRET"),
	}
	config.Zoho = zoho.Settings{
		APIURL:         optional("ZOHO_API_URL", "https://www.zohoapis.in"),
		AccountsURL:    optional("ZOHO_ACCOUNTS_URL", "https://accounts.zoho.in"),
		ClientID:       required("ZOHO_CLIENT_ID"),
		ClientSecret:   required("ZOHO_CLIENT_SECRET"),
		RefreshToken:   required("ZOHO_REFRESH_TOKEN"),
		Organization:   required("ZOHO_ORGANIZATION_ID"),
		AccountID:      required("ZOHO_ACCOUNT_ID"),
		PaymentIDField: optional("ZOHO_PAYMENT_ID_FIELD", "cf_razorpay_payment_id"),
	}
	config.SignIn = signin.Settings{
		Issuer:       optional("GOOGLE_ISSUER", "https://accounts.google.com"),
		ClientID:     required("GOOGLE_CLIENT_ID"),
		ClientSecret: required("GOOGLE_CLIENT_SECRET"),
		PublicURL:    strings.TrimSuffix(required("PUBLIC_URL"), "/"),
		SessionKey:   required("SESSION_KEY"),
		Viewers:      list("REVIEW_VIEWERS"),
		Finance:      list("REVIEW_FINANCE"),
	}
	if key := config.SignIn.SessionKey; key != "" && len(key) < 32 {
		problems = append(problems, errors.New("SESSION_KEY is shorter than 32 characters"))
	}
	// A little under Zoho's 30, because network delays can bunch calls together.
	calls, err := strconv.Atoi(optional("ZOHO_CALLS_PER_MINUTE", "28"))
	if err != nil || calls < 1 {
		problems = append(problems, errors.New("ZOHO_CALLS_PER_MINUTE is not a number above zero"))
	}
	config.ZohoCallsPerMinute = calls
	return config, errors.Join(problems...)
}

// list reads values separated by commas.
func list(name string) []string {
	var values []string
	for value := range strings.SplitSeq(os.Getenv(name), ",") {
		if value = strings.TrimSpace(value); value != "" {
			values = append(values, value)
		}
	}
	return values
}
