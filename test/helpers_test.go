package test

import (
	"context"
	"crypto/rand"
	"fmt"
	"math"
	mrand "math/rand"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/joho/godotenv"

	cyborgdb "github.com/cyborginc/cyborgdb-go"
	"github.com/cyborginc/cyborgdb-go/internal"
)

// TestMain is the single entry point for all tests in this package
func TestMain(m *testing.M) {
	// Load environment variables (ignore error - file may not exist)
	_ = godotenv.Load("../.env.local")

	// Validate test environment
	if os.Getenv("CYBORGDB_API_KEY") == "" {
		fmt.Println("ERROR: CYBORGDB_API_KEY environment variable is required for testing")
		os.Exit(1)
	}

	// Initialize api contract test data
	initAPIContractTestData()

	// Run tests
	code := m.Run()

	// Cleanup api contract test resources
	cleanupAPIContractTests()
	cleanupTrainedIndex()

	os.Exit(code)
}

// generateRandomKey generates a cryptographically secure 32-byte key
func generateRandomKey() []byte {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	return key
}

// generateUniqueName generates a unique name with the given prefix
func generateUniqueName(prefix string) string {
	if prefix == "" {
		prefix = "test_"
	}
	return fmt.Sprintf("%s%s", prefix, uuid.New().String())
}

// generateTestVectors generates test vectors with varied values
func generateTestVectors(count, dimension int) [][]float32 {
	vectors := make([][]float32, count)
	for i := 0; i < count; i++ {
		vectors[i] = make([]float32, dimension)
		for j := 0; j < dimension; j++ {
			vectors[i][j] = float32(i*dimension+j) / 1000.0
		}
	}
	return vectors
}

// visibleIDs returns every id QueryMetadata currently reports, or nil on error
// — the index may not be queryable for a moment right after creation.
func visibleIDs(index *cyborgdb.Collection) map[string]bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := index.QueryMetadata(ctx, cyborgdb.QueryMetadataParams{})
	if err != nil {
		return nil
	}
	seen := make(map[string]bool, len(resp.Results))
	for _, row := range resp.Results {
		seen[row.Id] = true
	}
	return seen
}

// waitForIDs blocks until every id in expected is visible to QueryMetadata.
//
// Upserts become visible asynchronously. A fixed sleep is the worst of both
// worlds — flaky on a loaded machine, wasted time on an idle one — so poll for
// the condition and fail with a useful message if it never arrives. Mirrors py
// tests/helpers.py wait_for_ids.
func waitForIDs(t *testing.T, index *cyborgdb.Collection, expected []string) {
	t.Helper()
	var missing []string
	ok := pollUntil(propagationTimeout, func() bool {
		seen := visibleIDs(index)
		missing = missing[:0]
		for _, id := range expected {
			if !seen[id] {
				missing = append(missing, id)
			}
		}
		return len(missing) == 0
	})
	if !ok {
		sort.Strings(missing)
		t.Fatalf("upserted ids still not visible after %v; missing %v", propagationTimeout, missing)
	}
}

// waitUntilIDsGone blocks until none of gone are visible — the delete-side
// counterpart to waitForIDs.
func waitUntilIDsGone(t *testing.T, index *cyborgdb.Collection, gone []string) {
	t.Helper()
	var remaining []string
	ok := pollUntil(propagationTimeout, func() bool {
		seen := visibleIDs(index)
		remaining = remaining[:0]
		for _, id := range gone {
			if seen[id] {
				remaining = append(remaining, id)
			}
		}
		return len(remaining) == 0
	})
	if !ok {
		sort.Strings(remaining)
		t.Fatalf("deleted ids still visible after %v: %v", propagationTimeout, remaining)
	}
}

// waitForCondition blocks until condition holds, for cases neither id helper
// expresses. description is what the failure message says was awaited.
func waitForCondition(t *testing.T, description string, condition func() bool) {
	t.Helper()
	if !pollUntil(propagationTimeout, condition) {
		t.Fatalf("timed out after %v waiting for: %s", propagationTimeout, description)
	}
}

// pollUntil polls a condition function at pollInterval until it returns true or timeout is reached.
// Returns true if condition was met, false if timeout occurred.
func pollUntil(timeout time.Duration, condition func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(pollInterval)
	}
	return false
}

// expectFailure runs check, which returns the incorrect behavior it observed,
// or "". While issue is open the test skips with that description; once check
// returns "" the test fails, so the wrapper is removed when the fix lands.
func expectFailure(t *testing.T, issue string, check func() string) {
	t.Helper()
	if observed := check(); observed != "" {
		t.Skipf("%s: %s", issue, observed)
	}
	t.Fatalf("%s no longer reproduces; remove the expectFailure wrapper", issue)
}

// Polling configuration
const (
	pollTimeout  = 10 * time.Second
	pollInterval = 500 * time.Millisecond
	// propagationTimeout bounds the id-visibility helpers. Longer than
	// pollTimeout because a cold index can take a few seconds to serve its
	// first query; matches py helpers.DEFAULT_TIMEOUT.
	propagationTimeout = 30 * time.Second
)

// getQueryResultItems extracts query result items from the Results union type.
// For single queries, returns the result array directly.
// For batch queries, returns only the first result set (use getBatchQueryResults for full batch validation).
func getQueryResultItems(results *internal.QueryResponseResults) []internal.QueryResultItem {
	if results == nil {
		return nil
	}
	if results.ArrayOfQueryResultItem != nil {
		return *results.ArrayOfQueryResultItem
	}
	if results.ArrayOfArrayOfQueryResultItem != nil && len(*results.ArrayOfArrayOfQueryResultItem) > 0 {
		return (*results.ArrayOfArrayOfQueryResultItem)[0]
	}
	return nil
}

// getBatchQueryResults extracts all result sets from a batch query.
// Returns a slice of result slices, one per query vector in the batch.
func getBatchQueryResults(results *internal.QueryResponseResults) [][]internal.QueryResultItem {
	if results == nil {
		return nil
	}
	if results.ArrayOfArrayOfQueryResultItem != nil {
		return *results.ArrayOfArrayOfQueryResultItem
	}
	// Single query result - wrap in outer slice for consistent interface
	if results.ArrayOfQueryResultItem != nil {
		return [][]internal.QueryResultItem{*results.ArrayOfQueryResultItem}
	}
	return nil
}

// generateRandomVectors generates random float32 vectors.
func generateRandomVectors(count, dimension int) [][]float32 {
	vectors := make([][]float32, count)
	for i := 0; i < count; i++ {
		vectors[i] = make([]float32, dimension)
		for j := 0; j < dimension; j++ {
			vectors[i][j] = mrand.Float32()
		}
	}
	return vectors
}

// vectorsApproxEqual checks if two float32 vectors are approximately equal.
func vectorsApproxEqual(a, b []float32) bool {
	const rtol = 1e-5
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		diff := math.Abs(float64(a[i]) - float64(b[i]))
		limit := rtol * math.Max(math.Abs(float64(a[i])), math.Abs(float64(b[i])))
		if diff > limit+1e-8 {
			return false
		}
	}
	return true
}

// testBaseURL returns the CyborgDB base URL from env or localhost default.
func testBaseURL() string {
	u := os.Getenv("CYBORGDB_BASE_URL")
	if u == "" {
		return "http://localhost:8000"
	}
	return u
}

// testAPIKey returns the CyborgDB API key from env.
func testAPIKey() string {
	return os.Getenv("CYBORGDB_API_KEY")
}

// newIsolatedClient creates a fresh CyborgDB client. Safe to call from any goroutine.
func newIsolatedClient(t *testing.T) *cyborgdb.Client {
	t.Helper()
	client, err := cyborgdb.NewClient(testBaseURL(), testAPIKey())
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	return client
}

// newIsolatedIndex creates a uniquely-named IVFFlat index with its own cleanup.
// Must be called from the test goroutine (uses t.Fatalf). Registers cleanup via t.Cleanup.
func newIsolatedIndex(t *testing.T, client *cyborgdb.Client, prefix string, dimension int32) (*cyborgdb.Collection, string) {
	t.Helper()
	name := generateUniqueName(prefix + "_")
	key := generateRandomKey()
	metric := "euclidean"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	index, err := client.CreateCollection(ctx, &cyborgdb.CreateCollectionParams{
		CollectionName: name,
		EncryptionKey:  key,
		Dimension:      &dimension,
		Metric:         &metric,
	})
	if err != nil {
		t.Fatalf("Failed to create index %s: %v", name, err)
	}
	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_ = index.DeleteCollection(cleanCtx)
	})
	return index, name
}

// concUpsertBatch upserts a batch of random vectors. Returns error instead of calling
// t.Fatal, making it safe to call from any goroutine.
func concUpsertBatch(index *cyborgdb.Collection, idPrefix string, count, dimension int) ([]string, error) {
	vectors := generateRandomVectors(count, dimension)
	ids := make([]string, count)
	for i := 0; i < count; i++ {
		ids[i] = fmt.Sprintf("%s_%d", idPrefix, i)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := index.UpsertVectors(ctx, ids, vectors, nil)
	if err != nil {
		return nil, fmt.Errorf("upsertBatch(%s): %w", idPrefix, err)
	}
	return ids, nil
}

// seedIndex upserts seed data from the test goroutine. Calls t.Fatalf on error.
func seedIndex(t *testing.T, index *cyborgdb.Collection, prefix string, count, dimension int) {
	t.Helper()
	ids, err := concUpsertBatch(index, prefix, count, dimension)
	if err != nil {
		t.Fatalf("seedIndex failed: %v", err)
	}
	// Seeding is not complete until the rows are readable; waiting here saves
	// every caller a fixed sleep.
	waitForIDs(t, index, ids)
}
