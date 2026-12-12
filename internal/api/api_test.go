package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ellanetworks/ims/version"
)

func TestGetStatus(t *testing.T) {
	h := testHandler(t, Config{Logger: slog.New(slog.DiscardHandler)})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/status", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}

	var resp struct {
		Result Status `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}

	if want := (Status{Version: version.Get().Version, Revision: version.Get().Revision, Initialized: true}); resp.Result != want {
		t.Fatalf("status = %+v, want %+v", resp.Result, want)
	}
}

func TestGetStatusEncryptionKey(t *testing.T) {
	for _, keyType := range []string{"file", "pkcs11"} {
		t.Run(keyType, func(t *testing.T) {
			h := testHandler(t, Config{Logger: slog.New(slog.DiscardHandler), EncryptionKey: keyType})

			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/status", nil))

			if rec.Code != http.StatusOK {
				t.Fatalf("code = %d", rec.Code)
			}

			var resp struct {
				Result Status `json:"result"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}

			if resp.Result.EncryptionKey != keyType {
				t.Fatalf("encryption_key = %q, want %q", resp.Result.EncryptionKey, keyType)
			}
		})
	}
}
