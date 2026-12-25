package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/haiquand/drey/internal/store"
)

func TestWriteStoreErrorMapsBusyTo503(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		err      error
		wantCode int
		wantSlug string
	}{
		{"busy", fmt.Errorf("wrapped: %w", store.ErrBusy), http.StatusServiceUnavailable, "database_busy"},
		{"not found", store.ErrNotFound, http.StatusNotFound, "not_found"},
		{"conflict", store.ErrConflict, http.StatusConflict, "conflict"},
		{"invalid", store.ErrInvalid, http.StatusBadRequest, "invalid_request"},
		{"no secret key", store.ErrNoSecretKey, http.StatusInternalServerError, "internal_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			writeStoreError(rec, tc.err)
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.wantSlug) {
				t.Fatalf("body = %q, want code %q", rec.Body.String(), tc.wantSlug)
			}
		})
	}
}
