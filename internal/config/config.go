// Package config reads the service's settings from the environment.
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

type Config struct {
	Port        string
	DatabaseURL string
	QueueURL    string
	// WebhookSecrets holds the current secret, and the previous one while it is being changed.
	WebhookSecrets []string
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
	config := Config{
		Port:        Port(),
		DatabaseURL: os.Getenv("DATABASE_URL"),
		QueueURL:    os.Getenv("QUEUE_URL"),
	}
	for secret := range strings.SplitSeq(os.Getenv("RAZORPAY_WEBHOOK_SECRETS"), ",") {
		if secret = strings.TrimSpace(secret); secret != "" {
			config.WebhookSecrets = append(config.WebhookSecrets, secret)
		}
	}

	var problems []error
	for name, missing := range map[string]bool{
		"DATABASE_URL":             config.DatabaseURL == "",
		"QUEUE_URL":                config.QueueURL == "",
		"RAZORPAY_WEBHOOK_SECRETS": len(config.WebhookSecrets) == 0,
	} {
		if missing {
			problems = append(problems, fmt.Errorf("%s is not set", name))
		}
	}
	return config, errors.Join(problems...)
}
