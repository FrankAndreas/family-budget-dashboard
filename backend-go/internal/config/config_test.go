package config_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/config"
)

// lookup is os.LookupEnv over these variables only.
func lookup(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
}

// from reads the settings from these variables only.
func from(t *testing.T, env map[string]string) config.Settings {
	t.Helper()
	found, err := config.FromEnv(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Compose sets most variables empty: that means the default, as unset does. CORS_ORIGINS alone differs (below).
func TestEmptySettingsAreTheDefaults(t *testing.T) {
	want := config.Settings{
		DatabaseURL: "sqlite:///./data/budget.db", AttachmentsDir: "data/attachments", DefaultLanguage: "de",
		CORSOrigins: []string{"http://localhost:3000", "http://127.0.0.1:3000"},
		AIModel:     "google/gemma-4-31B-it", AIReadsPerHour: 30,
	}
	empty := map[string]string{"DATABASE_URL": "", "ATTACHMENTS_DIR": "", "DEFAULT_LANGUAGE": "",
		"RECEIPT_AI_MODEL": "", "RECEIPT_AI_READS_PER_HOUR": ""}
	for _, env := range []map[string]string{nil, empty} {
		if s := from(t, env); !reflect.DeepEqual(s, want) {
			t.Errorf("settings = %+v\nwant       %+v", s, want)
		}
	}
}

func TestSettingsFromTheEnvironment(t *testing.T) {
	s := from(t, map[string]string{
		"DATABASE_URL": "sqlite:////data/b.db", "ATTACHMENTS_DIR": "/srv/receipts", "DEFAULT_LANGUAGE": "en",
		"CORS_ORIGINS": "http://a.example, http://b.example", "INBOUND_SECRET": " s3 ",
		"INFOMANIAK_AI_TOKEN": "tok", "INFOMANIAK_AI_PRODUCT_ID": "42", "RECEIPT_AI_MODEL": "m",
		"RECEIPT_AI_READS_PER_HOUR": " 1_0 ", "RECEIPT_AI_FAKE": "1",
		"INVENTORY_URL": " http://inventory:8000/ ", "INVENTORY_PUBLIC_URL": " https://inventory.example.ch ",
	})
	// The origins are not trimmed, the secret and the AI's values neither; the inventory's addresses are
	want := config.Settings{
		DatabaseURL: "sqlite:////data/b.db", AttachmentsDir: "/srv/receipts", DefaultLanguage: "en",
		CORSOrigins: []string{"http://a.example", " http://b.example"}, InboundSecret: " s3 ",
		AIToken: "tok", AIProductID: "42", AIModel: "m", AIReadsPerHour: 10, AIFake: true,
		InventoryURL: "http://inventory:8000/", InventoryPublicURL: "https://inventory.example.ch",
	}
	if !reflect.DeepEqual(s, want) {
		t.Errorf("settings = %+v\nwant       %+v", s, want)
	}
	// i18n takes "de" or "en" as written; anything else is German. The fake is on for "1" only
	for _, language := range []string{"fr", "EN", " en"} {
		if s := from(t, map[string]string{"DEFAULT_LANGUAGE": language, "RECEIPT_AI_FAKE": "true"}); s.DefaultLanguage != "de" || s.AIFake {
			t.Errorf("DEFAULT_LANGUAGE=%q, RECEIPT_AI_FAKE=true: %q, %v", language, s.DefaultLanguage, s.AIFake)
		}
	}
}

// main.py: os.getenv("CORS_ORIGINS", default).split(","): set but empty, it names no origin.
func TestEmptyCORSOriginsAllowNone(t *testing.T) {
	if got := from(t, map[string]string{"CORS_ORIGINS": ""}).CORSOrigins; !reflect.DeepEqual(got, []string{""}) {
		t.Errorf("origins = %q", got)
	}
}

// attachments.directory: "attachments" next to the database file.
func TestAttachmentsAreBesideTheDatabase(t *testing.T) {
	for url, want := range map[string]string{
		"sqlite:////app/data/budget.db": "/app/data/attachments",
		"sqlite:///./data/budget.db":    "data/attachments",
		"sqlite:///budget.db":           "attachments",
	} {
		if got := from(t, map[string]string{"DATABASE_URL": url}).AttachmentsDir; got != want {
			t.Errorf("%s: %s, want %s", url, got, want)
		}
	}
}

// receipt_ai.Settings.from_env: what is no integer is 30; zero or less switches the AI off.
func TestReadsPerHour(t *testing.T) {
	for value, want := range map[string]int{
		"": 30, "abc": 30, "1.5": 30, "  ": 30, "5": 5, "+7": 7, "-3": -3, "0": 0, "1__0": 30, "_1": 30, "1_": 30, "--1": 30,
		"99999999999999999999": int(^uint(0) >> 1),
	} {
		if got := from(t, map[string]string{"RECEIPT_AI_READS_PER_HOUR": value}).AIReadsPerHour; got != want {
			t.Errorf("RECEIPT_AI_READS_PER_HOUR=%q: %d, want %d", value, got, want)
		}
	}
}

func TestAURLThatIsNotSQLiteIsAnError(t *testing.T) {
	for _, url := range []string{"postgresql://user:hunter2@host/db", "sqlite://", "sqlite:///", "sqlite:///:memory:", "  ", "budget.db"} {
		_, err := config.FromEnv(lookup(map[string]string{"DATABASE_URL": url}))
		if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("DATABASE_URL=%q: %v", url, err)
		}
	}
}

func TestDatabaseURLAloneForTheCommands(t *testing.T) {
	get := func(name string) string { return map[string]string{"DATABASE_URL": "sqlite:////x/y.db"}[name] }
	if got := config.DatabaseURL(get); got != "sqlite:////x/y.db" {
		t.Errorf("DatabaseURL = %q", got)
	}
}
