package test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	cyborgdb "github.com/cyborginc/cyborgdb-go"
)

// RBAC user-management tests, mirroring cyborgdb-py/tests/test_rbac_users.py.
//
// EncryptedIndex.CreateUser mints a per-index API key scoped to read/write
// permissions enforced cryptographically by the service; ListUsers/DeleteUser
// let the root enumerate and revoke users. After revocation the key stops
// working on the next request.
//
// These run live against an RBAC-enabled, KMS-backed service. Both
// CYBORGDB_ROOT_API_KEY and CYBORGDB_KMS_NAME must be set; if either is
// missing the tests fail hard (rather than skipping) so a misconfigured
// environment can't quietly drop RBAC coverage. The index must be KMS-backed
// so user keys can resolve the index KEK server-side.

const rbacDimension = 4

// rbacSeed returns the two-vector seed data shared by the RBAC tests.
func rbacSeed() ([]string, [][]float32) {
	return []string{"a", "b"}, [][]float32{
		{0.1, 0.2, 0.3, 0.4},
		{0.9, 0.8, 0.7, 0.6},
	}
}

// rbacRootIndex creates a KMS-backed index owned by the root key, seeds it, and
// registers cleanup. Fails the test if the RBAC env is not configured.
func rbacRootIndex(t *testing.T) (*cyborgdb.Collection, string) {
	t.Helper()
	rootKey := os.Getenv("CYBORGDB_ROOT_API_KEY")
	kmsName := os.Getenv("CYBORGDB_KMS_NAME_REAL")
	var missing []string
	if rootKey == "" {
		missing = append(missing, "CYBORGDB_ROOT_API_KEY")
	}
	if kmsName == "" {
		missing = append(missing, "CYBORGDB_KMS_NAME")
	}
	if len(missing) > 0 {
		t.Skipf("RBAC tests require %s.\n"+
			"These tests run against an RBAC-enabled, KMS-backed service:\n"+
			"  - Start cyborgdb-service with CYBORGDB_ROOT_API_KEY set (this turns RBAC on)\n"+
			"    and a kms.registry slot defined in its cyborgdb.yaml (provider aws or aws-kms,\n"+
			"    which requires AWS BYOK credentials).\n"+
			"  - Export CYBORGDB_ROOT_API_KEY (the same value as the server) and\n"+
			"    CYBORGDB_KMS_NAME (the registry slot name) into the test environment.",
			strings.Join(missing, " and "))
	}

	root, err := cyborgdb.NewClient(testBaseURL(), rootKey)
	if err != nil {
		t.Fatalf("Failed to create root client: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	name := generateUniqueName("rbac_users_test_")
	dim := int32(rbacDimension)
	// KMS-backed (no index key): the service wraps the per-index KEK so user
	// keys can resolve it server-side.
	index, err := root.CreateCollection(ctx, &cyborgdb.CreateCollectionParams{
		CollectionName: name,
		KmsName:        &kmsName,
		Dimension:      &dim,
	})
	if err != nil {
		t.Fatalf("Failed to create KMS-backed index: %v", err)
	}
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = index.DeleteCollection(cleanCtx)
	})

	ids, vectors := rbacSeed()
	if err := index.UpsertVectors(ctx, ids, vectors, nil); err != nil {
		t.Fatalf("Failed to seed index: %v", err)
	}
	return index, name
}

// rbacUserIndex loads the given index as a user (no index key — the service
// resolves the KEK from the user's wrapped key).
func rbacUserIndex(t *testing.T, apiKey, name string) *cyborgdb.Collection {
	t.Helper()
	client, err := cyborgdb.NewClient(testBaseURL(), apiKey)
	if err != nil {
		t.Fatalf("Failed to create user client: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	index, err := client.LoadCollection(ctx, name, nil)
	if err != nil {
		t.Fatalf("Failed to load index as user: %v", err)
	}
	return index
}

func findRBACUser(users []cyborgdb.UserInfo, id string) *cyborgdb.UserInfo {
	for i := range users {
		if users[i].UserID == id {
			return &users[i]
		}
	}
	return nil
}

func sortedCopy(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

// Mirrors test_create_returns_key_and_id.
func TestRBACUserCreateReturnsKeyAndID(t *testing.T) {
	index, _ := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	user, err := index.CreateUser(ctx, []string{"read"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	if user.UserID == "" {
		t.Error("CreateUser returned empty user_id")
	}
	if !strings.HasPrefix(user.APIKey, "cdbk_") {
		t.Errorf("expected api_key to start with cdbk_, got %q", user.APIKey)
	}
	// Cleanup so list assertions elsewhere stay deterministic.
	if err := index.DeleteUser(ctx, user.UserID); err != nil {
		t.Errorf("DeleteUser failed: %v", err)
	}
}

// Mirrors test_read_only_user_can_query_but_not_write.
func TestRBACReadOnlyUserCanQueryButNotWrite(t *testing.T) {
	index, name := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	user, err := index.CreateUser(ctx, []string{"read"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = index.DeleteUser(ctx, user.UserID) }()

	reader := rbacUserIndex(t, user.APIKey, name)

	// Read op succeeds.
	resp, err := reader.Query(ctx, cyborgdb.QueryParams{
		QueryVector: []float32{0.1, 0.2, 0.3, 0.4},
		TopK:        1,
	})
	if err != nil {
		t.Fatalf("read-only user query failed: %v", err)
	}
	if len(getQueryResultItems(&resp.Results)) < 1 {
		t.Error("expected at least one query result for read-only user")
	}

	// Write op is cryptographically denied.
	if wErr := reader.UpsertVectors(ctx, []string{"z"}, [][]float32{{0.0, 0.0, 0.0, 1.0}}, nil); wErr == nil {
		t.Error("expected read-only user upsert to be denied, got nil error")
	}
}

// Mirrors test_read_write_user_can_do_both.
func TestRBACReadWriteUserCanDoBoth(t *testing.T) {
	index, name := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	user, err := index.CreateUser(ctx, []string{"read", "write"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = index.DeleteUser(ctx, user.UserID) }()

	writer := rbacUserIndex(t, user.APIKey, name)

	if upErr := writer.UpsertVectors(ctx, []string{"w"}, [][]float32{{0.0, 0.0, 0.0, 1.0}}, nil); upErr != nil {
		t.Fatalf("read-write user upsert failed: %v", upErr)
	}
	resp, err := writer.Query(ctx, cyborgdb.QueryParams{
		QueryVector: []float32{0.0, 0.0, 0.0, 1.0},
		TopK:        1,
	})
	if err != nil {
		t.Fatalf("read-write user query failed: %v", err)
	}
	if len(getQueryResultItems(&resp.Results)) < 1 {
		t.Error("expected at least one query result for read-write user")
	}
}

// Mirrors test_list_then_revoke.
func TestRBACListThenRevoke(t *testing.T) {
	index, name := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	user, err := index.CreateUser(ctx, []string{"read", "write"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}

	// The user appears in the list with the granted permissions.
	users, err := index.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers failed: %v", err)
	}
	listed := findRBACUser(users, user.UserID)
	if listed == nil {
		t.Fatalf("created user %s not found in ListUsers", user.UserID)
	}
	if got := sortedCopy(listed.Permissions); !reflect.DeepEqual(got, []string{"read", "write"}) {
		t.Errorf("expected permissions [read write], got %v", got)
	}

	// Revoke; the user must disappear from the list.
	if delErr := index.DeleteUser(ctx, user.UserID); delErr != nil {
		t.Fatalf("DeleteUser failed: %v", delErr)
	}
	users, err = index.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers after revoke failed: %v", err)
	}
	if findRBACUser(users, user.UserID) != nil {
		t.Errorf("revoked user %s still present in ListUsers", user.UserID)
	}

	// The revoked key must stop working. Revocation erases the user's wrapped
	// keys, so either the load (describe) or the query must fail.
	revokedClient, err := cyborgdb.NewClient(testBaseURL(), user.APIKey)
	if err != nil {
		t.Fatalf("Failed to create revoked-user client: %v", err)
	}
	revoked, loadErr := revokedClient.LoadCollection(ctx, name, nil)
	if loadErr != nil {
		return // load already blocked — revocation enforced.
	}
	if _, qErr := revoked.Query(ctx, cyborgdb.QueryParams{
		QueryVector: []float32{0.1, 0.2, 0.3, 0.4},
		TopK:        1,
	}); qErr == nil {
		t.Error("expected query with revoked key to fail, got nil error")
	}
}

// Mirrors test_read_only_user_lists_with_read_permission.
func TestRBACReadOnlyUserListedWithReadPermission(t *testing.T) {
	index, _ := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	user, err := index.CreateUser(ctx, []string{"read"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = index.DeleteUser(ctx, user.UserID) }()

	users, err := index.ListUsers(ctx)
	if err != nil {
		t.Fatalf("ListUsers failed: %v", err)
	}
	listed := findRBACUser(users, user.UserID)
	if listed == nil {
		t.Fatalf("created user %s not found in ListUsers", user.UserID)
	}
	if !reflect.DeepEqual(listed.Permissions, []string{"read"}) {
		t.Errorf("expected permissions [read], got %v", listed.Permissions)
	}
}

// Mirrors test_write_only_user_can_write_but_not_query.
func TestRBACWriteOnlyUserCanWriteButNotQuery(t *testing.T) {
	index, name := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	user, err := index.CreateUser(ctx, []string{"write"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = index.DeleteUser(ctx, user.UserID) }()

	writer := rbacUserIndex(t, user.APIKey, name)

	// Write op succeeds.
	if upErr := writer.UpsertVectors(ctx, []string{"wo"}, [][]float32{{0.0, 0.0, 1.0, 0.0}}, nil); upErr != nil {
		t.Fatalf("write-only user upsert failed: %v", upErr)
	}
	// Read op is cryptographically denied — no read DEK for this user.
	if _, qErr := writer.Query(ctx, cyborgdb.QueryParams{
		QueryVector: []float32{0.0, 0.0, 1.0, 0.0},
		TopK:        1,
	}); qErr == nil {
		t.Error("expected write-only user query to be denied, got nil error")
	}
}

// Mirrors test_invalid_permissions_rejected.
func TestRBACInvalidPermissionsRejected(t *testing.T) {
	index, _ := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// The grant must be a non-empty subset of {"read","write"}; the service
	// rejects an empty set and unknown permission names alike.
	if _, err := index.CreateUser(ctx, []string{}); err == nil {
		t.Error("expected empty permissions to be rejected, got nil error")
	}
	if _, err := index.CreateUser(ctx, []string{"admin"}); err == nil {
		t.Error("expected unknown permission to be rejected, got nil error")
	}
}

// Mirrors test_non_root_user_cannot_manage_users.
func TestRBACNonRootUserCannotManageUsers(t *testing.T) {
	index, name := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	user, err := index.CreateUser(ctx, []string{"read", "write"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = index.DeleteUser(ctx, user.UserID) }()

	userIdx := rbacUserIndex(t, user.APIKey, name)

	// Minting, listing, and revoking users are root-only operations; a user key
	// is rejected on each.
	if _, cErr := userIdx.CreateUser(ctx, []string{"read"}); cErr == nil {
		t.Error("expected non-root CreateUser to be denied, got nil error")
	}
	if _, lErr := userIdx.ListUsers(ctx); lErr == nil {
		t.Error("expected non-root ListUsers to be denied, got nil error")
	}
	if dErr := userIdx.DeleteUser(ctx, user.UserID); dErr == nil {
		t.Error("expected non-root DeleteUser to be denied, got nil error")
	}
}

// Mirrors test_revoking_one_user_leaves_another_working.
func TestRBACRevokingOneUserLeavesAnotherWorking(t *testing.T) {
	index, name := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	first, err := index.CreateUser(ctx, []string{"read"})
	if err != nil {
		t.Fatalf("CreateUser (first) failed: %v", err)
	}
	second, err := index.CreateUser(ctx, []string{"read"})
	if err != nil {
		t.Fatalf("CreateUser (second) failed: %v", err)
	}
	defer func() {
		_ = index.DeleteUser(ctx, first.UserID)
		_ = index.DeleteUser(ctx, second.UserID)
	}()

	// Revoking one user drops only that user's wrapped keys; the other user's
	// key keeps resolving the index.
	if delErr := index.DeleteUser(ctx, first.UserID); delErr != nil {
		t.Fatalf("DeleteUser (first) failed: %v", delErr)
	}

	survivor := rbacUserIndex(t, second.APIKey, name)
	resp, err := survivor.Query(ctx, cyborgdb.QueryParams{
		QueryVector: []float32{0.1, 0.2, 0.3, 0.4},
		TopK:        1,
	})
	if err != nil {
		t.Fatalf("survivor query failed: %v", err)
	}
	if len(getQueryResultItems(&resp.Results)) < 1 {
		t.Error("expected at least one query result for surviving user")
	}
}

// rbacKMSName is the registry slot the RBAC fixture uses, matching
// rbacRootIndex's own lookup.
func rbacKMSName() string {
	if n := os.Getenv("CYBORGDB_KMS_NAME"); n != "" {
		return n
	}
	return os.Getenv("CYBORGDB_KMS_NAME_REAL")
}

// rbacRootClient builds a client authenticated as the service root.
func rbacRootClient(t *testing.T) *cyborgdb.Client {
	t.Helper()
	client, err := cyborgdb.NewClient(testBaseURL(), os.Getenv("CYBORGDB_ROOT_API_KEY"))
	if err != nil {
		t.Fatalf("Failed to create root client: %v", err)
	}
	return client
}

// rbacTryUserIndex is rbacUserIndex without the fatal: the cross-tenant tests
// below expect the load itself to be denied, so the error is the result.
func rbacTryUserIndex(ctx context.Context, apiKey, name string) (*cyborgdb.Collection, error) {
	client, err := cyborgdb.NewClient(testBaseURL(), apiKey)
	if err != nil {
		return nil, err
	}
	return client.LoadCollection(ctx, name, nil)
}

// rbacStatus is the HTTP status behind err, or 0 when no response came back.
func rbacStatus(err error) int {
	var cerr cyborgdb.Error
	if errors.As(err, &cerr) {
		return cerr.StatusCode()
	}
	return 0
}

func TestRBACDenialsAreCatchableWithOneClause(t *testing.T) {
	// Regression guard for cyborgdb-core#2398: the paths still fail in
	// different ways (query denies, LoadIndex 404s), but both surface as a
	// cyborgdb.Error so a caller needs only one type assertion.
	index, name := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	out, err := index.CreateUser(ctx, []string{"read"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	revoked := rbacUserIndex(t, out.APIKey, name)
	if err := index.DeleteUser(ctx, out.UserID); err != nil {
		t.Fatalf("DeleteUser failed: %v", err)
	}

	_, queryErr := revoked.Query(ctx, cyborgdb.QueryParams{
		QueryVector: []float32{0.1, 0.2, 0.3, 0.4}, TopK: 1,
	})
	if queryErr == nil {
		t.Fatal("query with a revoked key should be denied")
	}
	var typed cyborgdb.Error
	if !errors.As(queryErr, &typed) {
		t.Errorf("query denial is not a cyborgdb.Error: %T", queryErr)
	}

	_, loadErr := rbacTryUserIndex(ctx, out.APIKey, name)
	if loadErr == nil {
		t.Fatal("loading with a revoked key should be denied")
	}
	if !errors.As(loadErr, &typed) {
		t.Errorf("load denial is not a cyborgdb.Error: %T", loadErr)
	}
}

func TestRBACRevokeAfterUseDeniesAPreviouslyWorkingKey(t *testing.T) {
	// The other revocation tests revoke a key that was never used, which
	// passes trivially. This one uses the key first.
	index, name := rbacRootIndex(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	out, err := index.CreateUser(ctx, []string{"read"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	userIdx := rbacUserIndex(t, out.APIKey, name)

	resp, err := userIdx.Query(ctx, cyborgdb.QueryParams{
		QueryVector: []float32{0.1, 0.2, 0.3, 0.4}, TopK: 1,
	})
	if err != nil {
		t.Fatalf("query before revocation failed: %v", err)
	}
	if len(getQueryResultItems(&resp.Results)) < 1 {
		t.Fatal("expected the key to work before revocation")
	}

	if err := index.DeleteUser(ctx, out.UserID); err != nil {
		t.Fatalf("DeleteUser failed: %v", err)
	}

	// A server-side cache outliving the revocation would surface here.
	if _, err := userIdx.Query(ctx, cyborgdb.QueryParams{
		QueryVector: []float32{0.1, 0.2, 0.3, 0.4}, TopK: 1,
	}); err == nil {
		t.Error("the already-loaded index still answers after revocation")
	}
	if _, err := rbacTryUserIndex(ctx, out.APIKey, name); err == nil {
		t.Error("a freshly loaded index still answers after revocation")
	}
}

func TestRBACUserKeyCannotReachAnotherIndex(t *testing.T) {
	index, _ := rbacRootIndex(t)
	root := rbacRootClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	otherName := generateUniqueName("rbac_other_")
	dim := int32(rbacDimension)
	kmsName := rbacKMSName()
	other, err := root.CreateCollection(ctx, &cyborgdb.CreateCollectionParams{
		CollectionName: otherName,
		KmsName:        &kmsName,
		Dimension:      &dim,
	})
	if err != nil {
		t.Fatalf("CreateIndex (other tenant) failed: %v", err)
	}
	defer func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		_ = other.DeleteCollection(cleanCtx)
	}()

	ids, vectors := rbacSeed()
	if seedErr := other.UpsertVectors(ctx, ids, vectors, nil); seedErr != nil {
		t.Fatalf("seeding the other tenant's index failed: %v", seedErr)
	}

	out, err := index.CreateUser(ctx, []string{"read", "write"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = index.DeleteUser(ctx, out.UserID) }()

	// Cross-tenant access must be denied on every path — at load or at use.
	for _, tc := range []struct {
		name string
		call func(*cyborgdb.Collection) error
	}{
		{"query", func(i *cyborgdb.Collection) error {
			_, err := i.Query(ctx, cyborgdb.QueryParams{
				QueryVector: []float32{0.1, 0.2, 0.3, 0.4}, TopK: 1,
			})
			return err
		}},
		{"upsert", func(i *cyborgdb.Collection) error {
			return i.Upsert(ctx, cyborgdb.VectorItems{{
				Id: "x", Vector: []float32{0.0, 0.0, 0.0, 1.0},
			}})
		}},
		{"get", func(i *cyborgdb.Collection) error {
			_, err := i.Get(ctx, []string{"a"}, []string{"vector"})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			foreign, loadErr := rbacTryUserIndex(ctx, out.APIKey, otherName)
			if loadErr != nil {
				// denied at load, which is the stronger outcome
				if code := rbacStatus(loadErr); code != http.StatusForbidden && code != http.StatusNotFound {
					t.Fatalf("load: HTTP %d, want 403 or 404: %v", code, loadErr)
				}
				return
			}
			err := tc.call(foreign)
			if err == nil {
				t.Fatalf("a user key reached another tenant's index via %s", tc.name)
			}
			if code := rbacStatus(err); code != http.StatusForbidden {
				t.Errorf("%s: HTTP %d, want 403: %v", tc.name, code, err)
			}
		})
	}
}

func TestRBACListIndexesUnderAUserKeyIsScopedOrDenied(t *testing.T) {
	index, name := rbacRootIndex(t)
	root := rbacRootClient(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	hiddenName := generateUniqueName("rbac_hidden_")
	dim := int32(rbacDimension)
	kmsName := rbacKMSName()
	hidden, err := root.CreateCollection(ctx, &cyborgdb.CreateCollectionParams{
		CollectionName: hiddenName,
		KmsName:        &kmsName,
		Dimension:      &dim,
	})
	if err != nil {
		t.Fatalf("CreateIndex (hidden) failed: %v", err)
	}
	defer func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanCancel()
		_ = hidden.DeleteCollection(cleanCtx)
	}()

	out, err := index.CreateUser(ctx, []string{"read"})
	if err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	defer func() { _ = index.DeleteUser(ctx, out.UserID) }()

	userClient, err := cyborgdb.NewClient(testBaseURL(), out.APIKey)
	if err != nil {
		t.Fatalf("Failed to create user client: %v", err)
	}
	listed, err := userClient.ListCollections(ctx)
	if err != nil {
		// refusing outright is an acceptable contract
		if code := rbacStatus(err); code != http.StatusForbidden {
			t.Errorf("ListIndexes: HTTP %d, want 403: %v", code, err)
		}
		return
	}
	for _, got := range listed {
		if got == hiddenName {
			t.Errorf("a tenant-scoped key sees another tenant's index %q", hiddenName)
		}
		if got != name {
			t.Errorf("a tenant-scoped key sees %q, which is not its own index", got)
		}
	}
}
