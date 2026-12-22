package api

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
)

// A fault answers as Starlette does, wherever it happens: 500, the text "Internal Server Error", nothing of what went
// wrong (the frontend shows any "detail" to the family). The log has it.
func TestAFaultAnswersAsStarlette(t *testing.T) {
	s, mux := newServer(Deps{})
	fail := errors.New("disk on fire")
	huma.Register(s.api, huma.Operation{OperationID: "fails", Method: http.MethodGet, Path: "/fails"},
		func(context.Context, *struct{}) (*healthOutput, error) { return nil, fail })
	huma.Register(s.api, huma.Operation{OperationID: "guard", Method: http.MethodGet, Path: "/guard",
		Middlewares: huma.Middlewares{func(ctx huma.Context, _ func(huma.Context)) { apierr.Write(s.api, ctx, fail) }}},
		func(context.Context, *struct{}) (*healthOutput, error) { return &healthOutput{}, nil })
	huma.Register(s.api, huma.Operation{OperationID: "panics", Method: http.MethodGet, Path: "/panics"},
		func(context.Context, *struct{}) (*healthOutput, error) { panic("disk on fire") })
	handler := s.handler(mux)

	for _, path := range []string{"/fails", "/guard", "/panics"} {
		var logged bytes.Buffer
		before := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Origin", "http://localhost:3000")
		handler.ServeHTTP(rec, req)
		slog.SetDefault(before)
		if rec.Code != http.StatusInternalServerError || rec.Body.String() != "Internal Server Error" ||
			rec.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("GET %s = %d %q %q", path, rec.Code, rec.Header().Get("Content-Type"), rec.Body)
		}
		if !strings.Contains(logged.String(), "level=ERROR") || !strings.Contains(logged.String(), "disk on fire") {
			t.Errorf("GET %s logged %q", path, logged.String())
		}
	}
}

// Asking for text gets no other answer than anybody gets.
func TestAcceptingTextChangesNothing(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("Accept", "text/plain")
	New(Deps{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"status":"ok","db":"connected"}` ||
		rec.Header().Get("Content-Type") != "application/json" {
		t.Errorf("%d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
}
