package httpadapter

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/heohlee/tkt/internal/application"
	"github.com/heohlee/tkt/internal/domain"
)

// TestMapError proves the D5 status mapping: typed domain errors become the
// right status codes with their English messages, InvalidCredentialsError is
// a single generic 401, and unknown errors degrade to 500 "Internal server
// error" (never leaking internal text).
func TestMapError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantMsg    string
	}{
		{"validation", &domain.ValidationError{Field: "title", Message: domain.ErrMsgTitleRequired}, 422, domain.ErrMsgTitleRequired},
		{"invalid transition", domain.NewInvalidTransitionError(domain.StateNew, domain.StateClosed), 422, "transition not allowed from new to closed"},
		{"reopen reason required", domain.NewReopenReasonRequiredError(), 422, domain.ErrMsgReopenReasonRequired},
		{"inactive user", domain.NewInactiveUserError("user"), 422, domain.ErrMsgUserInactive},
		{"reassign reason required", domain.NewReassignReasonRequiredError(), 422, domain.ErrMsgReassignReasonRequired},
		{"forbidden", domain.NewForbiddenError(domain.ErrMsgUserCannotTransition), 403, domain.ErrMsgUserCannotTransition},
		{"invalid priority", &domain.InvalidPriorityError{Field: "priority", Message: domain.ErrMsgInvalidPriority}, 422, domain.ErrMsgInvalidPriority},
		{"not found", &domain.NotFoundError{Kind: "ticket", ID: int64(7)}, 404, "ticket not found"},
		{"duplicate", &domain.DuplicateError{Kind: "user", Name: "ana@example.com"}, 409, `user "ana@example.com" already exists`},
		{"referenced", &domain.ReferencedError{Kind: "user", ID: int64(7)}, 409, "user is referenced and cannot be deleted"},
		{"invalid credentials", &application.InvalidCredentialsError{}, 401, application.ErrMsgInvalidCredentials},
		{"unknown", errors.New("boom"), 500, "Internal server error"},
		{"wrapped unknown", fmt.Errorf("wrap: %w", errors.New("boom")), 500, "Internal server error"},
		{"wrapped validation", fmt.Errorf("wrap: %w", &domain.ValidationError{Field: "title", Message: domain.ErrMsgTitleRequired}), 422, domain.ErrMsgTitleRequired},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, msg := mapError(tt.err)
			if status != tt.wantStatus {
				t.Errorf("mapError(%v) status = %d, want %d", tt.err, status, tt.wantStatus)
			}
			if msg != tt.wantMsg {
				t.Errorf("mapError(%v) message = %q, want %q", tt.err, msg, tt.wantMsg)
			}
		})
	}
}

// TestMapErrorVersionConflictIs409 pins finding (a) of the save contract: a
// guarded workflow write refused because another save landed while the request
// was in flight is a CONFLICT, not an internal failure. Before this arm existed
// ErrVersionConflict fell through to the default 500 and the client was told the
// server had broken.
func TestMapErrorVersionConflictIs409(t *testing.T) {
	status, msg := mapError(application.ErrVersionConflict)
	if status != http.StatusConflict {
		t.Errorf("mapError(ErrVersionConflict) status = %d, want 409", status)
	}
	if msg != versionConflictMessage {
		t.Errorf("mapError(ErrVersionConflict) message = %q, want %q", msg, versionConflictMessage)
	}
	// The clone path wraps it, so the wrapped form must reach the same arm.
	status, msg = mapError(fmt.Errorf("clone workflow: %w", application.ErrVersionConflict))
	if status != http.StatusConflict {
		t.Errorf("wrapped status = %d, want 409", status)
	}
	if msg == "Internal server error" {
		t.Errorf("wrapped message = %q, must not be the generic failure", msg)
	}
}

// TestInvalidTransitionErrorKeepsTheDomainEnglishCopy pins S13 on the one
// status-table arm that interpolates values: the English message must stay the
// domain's own bytes (raw state identifiers), so a translated state label can
// never leak into an English instance. A target no catalogue names is a value
// the user typed, not chrome, so both locales render it exactly as given.
func TestInvalidTransitionErrorKeepsTheDomainEnglishCopy(t *testing.T) {
	request := func(locale string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/tickets/1/transition", nil)
		return r.WithContext(context.WithValue(r.Context(), ctxKeyInterfaceLanguage{}, locale))
	}

	status, msg := mapErrorFor(request("en"), domain.NewInvalidTransitionError(domain.StateCancelled, domain.StateInProgress))
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", status)
	}
	if want := "transition not allowed from cancelled to in_progress"; msg != want {
		t.Errorf("message = %q, want %q", msg, want)
	}

	for _, locale := range []string{"en", "es"} {
		status, msg := mapErrorFor(request(locale), domain.NewInvalidTransitionError(domain.StateCancelled, domain.State("bogus")))
		if status != http.StatusUnprocessableEntity {
			t.Fatalf("%s status = %d, want 422", locale, status)
		}
		if !strings.Contains(msg, "bogus") {
			t.Errorf("%s message = %q, want the raw identifier %q", locale, msg, "bogus")
		}
		if strings.Contains(msg, "Bogus") {
			t.Errorf("%s message = %q, must not re-case an unknown target", locale, msg)
		}
	}
}
