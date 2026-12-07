package cyborgdb

import (
	"context"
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
	if len(rec.Body) != 1 || rec.Body["permissions"] == nil {
		t.Errorf("body = %v, want only permissions", rec.Body)
	}
}
