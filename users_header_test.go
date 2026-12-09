package cyborgdb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// Every user-management call takes the index key in the X-Index-Key header,
// never the body, and leaves it off for a KMS-backed index, whose key the
// service resolves itself.
func TestUserCallsSendTheIndexKeyAsAHeader(t *testing.T) {
	calls := []struct {
		name   string
		status int
		reply  string
		call   func(*EncryptedIndex) error
	}{
		{"CreateUser", 200, `{"user_id":"u","api_key":"cdbk_x"}`, func(e *EncryptedIndex) error {
			_, err := e.CreateUser(context.Background(), []string{"read"})
			return err
		}},
		{"ListUsers", 200, `{"users":[]}`, func(e *EncryptedIndex) error {
			_, err := e.ListUsers(context.Background())
			return err
		}},
		{"DeleteUser", 204, ``, func(e *EncryptedIndex) error {
			return e.DeleteUser(context.Background(), "abc")
		}},
	}
	for _, c := range calls {
		t.Run(c.name+"/keyed", func(t *testing.T) {
			srv, rec := recordServer(t, c.status, c.reply)
			index, key := keyedIndex(t, srv.URL)
			if err := c.call(index); err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			if got := rec.Header.Get("X-Index-Key"); got != key {
				t.Errorf("X-Index-Key = %q, want the index key", got)
			}
			if _, inBody := rec.Body["index_key"]; inBody {
				t.Errorf("body carries index_key: %v", rec.Body)
			}
		})
		t.Run(c.name+"/kms", func(t *testing.T) {
			srv, rec := recordServer(t, c.status, c.reply)
			index, _ := keyedIndex(t, srv.URL)
			index.indexKey = nil // a KMS-backed index holds no key
			if err := c.call(index); err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			if _, sent := rec.Header["X-Index-Key"]; sent {
				t.Errorf("X-Index-Key sent for a KMS-backed index: %q", rec.Header.Get("X-Index-Key"))
			}
			if _, inBody := rec.Body["index_key"]; inBody {
				t.Errorf("body carries index_key: %v", rec.Body)
			}
		})
	}

	// The create body is just the permissions.
	srv, rec := recordServer(t, 200, `{"user_id":"u","api_key":"cdbk_x"}`)
	index, _ := keyedIndex(t, srv.URL)
	if _, err := index.CreateUser(context.Background(), []string{"read", "write"}); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if rec.Method != "POST" || rec.Path != "/v1/indexes/idx/users" {
		t.Errorf("request = %s %s, want POST /v1/indexes/idx/users", rec.Method, rec.Path)
	}
	if len(rec.Body) != 1 || !reflect.DeepEqual(rec.Body["permissions"], []any{"read", "write"}) {
		t.Errorf("body = %v, want only permissions [read write]", rec.Body)
	}
}

// No redirect is followed, to another origin or the same one, so X-Index-Key
// and X-API-Key never reach where it points. The 3xx comes back as an error.
func TestUserCallsRefuseRedirects(t *testing.T) {
	other, rec := recordServer(t, 200, `{"users":[]}`)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/v1/indexes/idx/users", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirector.Close)

	index, _ := keyedIndex(t, redirector.URL)
	_, err := index.ListUsers(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode() != http.StatusTemporaryRedirect {
		t.Fatalf("cross-origin redirect: err = %T %v, want *APIError with status 307", err, err)
	}
	if !strings.Contains(err.Error(), other.URL) {
		t.Errorf("error %q does not name the redirect target %s", err, other.URL)
	}
	if rec.Method != "" {
		t.Errorf("the other origin received %s %s with X-Index-Key %q", rec.Method, rec.Path, rec.Header.Get("X-Index-Key"))
	}

	followed := false
	mux := http.NewServeMux()
	mux.HandleFunc("/old/", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/v1/indexes/idx/users", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/v1/", func(w http.ResponseWriter, r *http.Request) { followed = true })
	same := httptest.NewServer(mux)
	t.Cleanup(same.Close)
	index, _ = keyedIndex(t, same.URL+"/old")
	if _, err := index.ListUsers(context.Background()); !errors.As(err, &apiErr) {
		t.Errorf("same-origin redirect: err = %T %v, want *APIError", err, err)
	}
	if followed {
		t.Error("a same-origin redirect was followed")
	}
}

// The generated client rejects an over-long index name before sending; that is
// a ValidationError, not a retryable TransportError. 128 characters is allowed.
func TestUserCallsRejectLongIndexNamesAsValidation(t *testing.T) {
	srv, _ := recordServer(t, 200, `{"users":[]}`)
	index, _ := keyedIndex(t, srv.URL)

	index.indexName = strings.Repeat("a", 129)
	_, err := index.ListUsers(context.Background())
	var verr *ValidationError
	if !errors.As(err, &verr) {
		t.Fatalf("129-char name: err = %T %v, want *ValidationError", err, err)
	}

	index.indexName = strings.Repeat("a", 128)
	if _, err := index.ListUsers(context.Background()); err != nil {
		t.Errorf("128-char name: %v", err)
	}
}
