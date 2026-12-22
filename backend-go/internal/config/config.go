// Package config reads the backend's settings from the environment, once at the start: what database.py, attachments.py,
// i18n.py, main.py, inbox.py, receipt_ai.py and inventory_client.py read where they use it. The hub's settings are the
// hub client's to read.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/pytext"
)

// Defaults of the settings that have one.
const (
	DefaultDatabaseURL    = "sqlite:///./data/budget.db"
	DefaultCORSOrigins    = "http://localhost:3000,http://127.0.0.1:3000"
	DefaultAIModel        = "google/gemma-4-31B-it"
	DefaultAIReadsPerHour = 30
	defaultLanguageValue  = "de"
)

// Settings are the backend's settings. An empty string: not set. A variable set empty counts as Python takes it: as
// unset, except CORS_ORIGINS (and, here alone, DATABASE_URL, which stops Python's start).
type Settings struct {
	DatabaseURL string
	// AttachmentsDir is where the receipt files are (ATTACHMENTS_DIR; else "attachments" beside the database).
	AttachmentsDir string
	// DefaultLanguage ("de" or "en") is the language of people who haven't picked one.
	DefaultLanguage string
	// CORSOrigins are the origins that may call the API from a browser besides its own.
	CORSOrigins []string
	// InboundSecret is the secret of the mail worker; empty: receipt mails are off.
	InboundSecret string
	// AIToken, AIProductID, AIModel and AIReadsPerHour are the Infomaniak AI's (receipt_ai.Settings).
	AIToken        string
	AIProductID    string
	AIModel        string
	AIReadsPerHour int
	// AIFake is for the browser tests (RECEIPT_AI_FAKE=1): fixed answers instead of the service.
	AIFake bool
	// InventoryURL is how the backend reaches the household inventory, InventoryPublicURL the browser's address of it;
	// either empty: the connection is off.
	InventoryURL       string
	InventoryPublicURL string
}

// FromEnv reads the settings through lookup (os.LookupEnv). The error names the variable that stops the start: only
// DATABASE_URL.
func FromEnv(lookup func(string) (string, bool)) (Settings, error) {
	getenv := func(name string) string {
		v, _ := lookup(name)
		return v
	}
	or := func(name, def string) string {
		if v := getenv(name); v != "" {
			return v
		}
		return def
	}
	// main.py: set but empty, it names no origin
	origins, set := lookup("CORS_ORIGINS")
	if !set {
		origins = DefaultCORSOrigins
	}
	url := DatabaseURL(getenv)
	file, err := databaseFile(url)
	if err != nil {
		return Settings{}, err
	}
	s := Settings{
		DatabaseURL:        url,
		AttachmentsDir:     or("ATTACHMENTS_DIR", filepath.Join(filepath.Dir(file), "attachments")),
		DefaultLanguage:    or("DEFAULT_LANGUAGE", defaultLanguageValue),
		CORSOrigins:        strings.Split(origins, ","),
		InboundSecret:      getenv("INBOUND_SECRET"),
		AIToken:            getenv("INFOMANIAK_AI_TOKEN"),
		AIProductID:        getenv("INFOMANIAK_AI_PRODUCT_ID"),
		AIModel:            or("RECEIPT_AI_MODEL", DefaultAIModel),
		AIReadsPerHour:     readsPerHour(getenv("RECEIPT_AI_READS_PER_HOUR")),
		AIFake:             getenv("RECEIPT_AI_FAKE") == "1",
		InventoryURL:       pytext.Strip(getenv("INVENTORY_URL")),
		InventoryPublicURL: pytext.Strip(getenv("INVENTORY_PUBLIC_URL")),
	}
	// i18n.default_language: exactly "de" or "en"
	if s.DefaultLanguage != "en" {
		s.DefaultLanguage = defaultLanguageValue
	}
	return s, nil
}

// DatabaseURL is DATABASE_URL with its default (database.py). The commands for a backup need only this one, and work
// whatever is wrong with the other settings.
func DatabaseURL(getenv func(string) string) string {
	if v := getenv("DATABASE_URL"); v != "" {
		return v
	}
	return DefaultDatabaseURL
}

// databaseFile is the file of the database URL. The error never repeats the URL: another database's may have a password.
func databaseFile(url string) (string, error) {
	file, ok := strings.CutPrefix(url, "sqlite:///")
	if !ok || file == "" || file == ":memory:" {
		if scheme, _, found := strings.Cut(url, "://"); found && scheme != "sqlite" {
			return "", fmt.Errorf("DATABASE_URL must be the sqlite:/// URL of a file, not this %s:// one", scheme)
		}
		return "", errors.New("DATABASE_URL must be the sqlite:/// URL of a file, like sqlite:////app/data/budget.db")
	}
	return file, nil
}

// readsPerHour is receipt_ai.Settings.from_env's `int(RECEIPT_AI_READS_PER_HOUR or 30)`: a value that is no integer is
// the default.
func readsPerHour(value string) int {
	n, ok := pyInt(pytext.Strip(value))
	if !ok {
		return DefaultAIReadsPerHour
	}
	return n
}

// pyInt is Python's int(text) of a stripped text: an optional sign and ASCII digits, which may be grouped by single
// underscores. (Python reads other scripts' digits too: not here.) A number beyond int range is clamped.
func pyInt(s string) (int, bool) {
	digits := strings.TrimLeft(s, "+-")
	if len(s)-len(digits) > 1 || digits == "" || strings.HasPrefix(digits, "_") || strings.HasSuffix(digits, "_") ||
		strings.Contains(digits, "__") {
		return 0, false
	}
	for _, r := range digits {
		if r != '_' && (r < '0' || r > '9') {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s[:len(s)-len(digits)]+strings.ReplaceAll(digits, "_", ""), 10, 64)
	if err != nil {
		if s[0] == '-' {
			return -int(^uint(0)>>1) - 1, true
		}
		return int(^uint(0) >> 1), true
	}
	return int(n), true
}

// Hub is the family hub's client as LogSummary needs it: it owns the addresses and the app's key (HUB_URL,
// HUB_PUBLIC_URL, HUB_APP_KEY), which the settings don't repeat.
type Hub interface {
	HubURL() string
	PublicURL() string
	AppKey() string
}

// LogSummary logs main.py's two start lines. Never a secret.
func (s Settings) LogSummary(hub Hub) {
	mails := "not configured (INBOUND_SECRET empty)"
	if s.InboundSecret != "" {
		mails = "configured"
	}
	slog.Info("Receipt mails: " + mails)
	slog.Info(fmt.Sprintf("Family hub: %s (logins at %s, app key %s)", hub.HubURL(), hub.PublicURL(), hub.AppKey()))
}
