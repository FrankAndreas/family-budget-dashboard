package ai

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/frankandreas/family-budget-dashboard/backend-go/internal/apierr"
)

// The limit counts for all of the preparation: also when what runs last, the filter, ends after it without a complaint.
func TestAPreparationThatEndsTooLateIsRefused(t *testing.T) {
	s := &Service{PrepareTimeout: time.Millisecond, Prepare: func(ctx context.Context, _ string, _ []byte) ([]Part, error) {
		<-ctx.Done()
		return []Part{{Text: "Brot 3.50"}}, nil
	}}
	parts, err := s.prepare(t.Context(), "a.pdf", nil)
	var refused *apierr.Error
	if !errors.As(err, &refused) || refused.Status != http.StatusBadRequest || parts != nil {
		t.Error(parts, err)
	}
}
