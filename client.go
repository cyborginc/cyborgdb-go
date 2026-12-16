// client.go
package cyborgdb

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/url"

	"github.com/cyborginc/cyborgdb-go/internal"
)

const (
	// KeySize is the required size in bytes for encryption keys (32 bytes for AES-256).
	KeySize = 32
)

var (
	// ErrInvalidKeyLength is returned when an encryption key is not 32 bytes.
	ErrInvalidKeyLength = fmt.Errorf("encryption key must be exactly 32 bytes")
	// ErrKeyGeneration is returned when key generation fails.
	ErrKeyGeneration = fmt.Errorf("failed to generate key")
	// ErrInvalidURL is returned when the base URL is invalid.
	ErrInvalidURL = fmt.Errorf("invalid base URL")
	// ErrMissingKeyOrKMS is returned when CreateCollection is called with
	// neither EncryptionKey nor KmsName set.
	ErrMissingKeyOrKMS = fmt.Errorf("create_collection requires exactly one of EncryptionKey or KmsName")
	// ErrNilParams is returned when CreateCollection is called with nil params.
	ErrNilParams = fmt.Errorf("params must not be nil")
)

// Client provides a high-level interface to the CyborgDB API (parallels the TypeScript SDK).
// It wraps the internal client and exposes ergonomic methods for managing encrypted collections
// and performing vector operations, handling auth and connection details.
//
// The Client supports:
//   - Creating and loading encrypted collections
//   - Listing collections
//   - Upserting/querying/deleting vectors via Collection
//   - Health checks
//
// All operations maintain end-to-end encryption for vector data.
type Client struct {
	internal *internal.Client // Embedded internal client
}

// GenerateKey returns a cryptographically secure 32-byte key for use with CyborgDB collections.
//
// The caller must persist this key securely; it cannot be recovered if lost.
//
// Returns:
//   - []byte: A 32-byte encryption key
//   - error: Any error that occurred during key generation
func GenerateKey() ([]byte, error) {
	key := make([]byte, KeySize)
	_, err := rand.Read(key)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrKeyGeneration, err)
	}
	return key, nil
}

// keyBytesToHex validates an optional 32-byte encryption key and returns its
// hex encoding. Returns (nil, nil) for an empty key — callers decide whether
// that's acceptable for the specific operation (it is for a KMS-backed
// collection; it isn't for one created with a key).
func keyBytesToHex(key []byte) (*string, error) {
	if len(key) == 0 {
		return nil, nil
	}
	if len(key) != KeySize {
		return nil, newValidationError(fmt.Errorf("%w, got %d", ErrInvalidKeyLength, len(key)))
	}
	h := fmt.Sprintf("%x", key)
	return &h, nil
}

// parseBaseURL validates the base URL before any client is constructed.
//
// url.Parse alone rejects almost nothing: it accepts "", "not-a-url" and
// "localhost:8080" without error (the last parses as scheme "localhost" with
// an empty host). Scheme and host are checked explicitly so a typo fails at
// construction rather than as a confusing DNS error on the first call.
func parseBaseURL(baseURL string) (*url.URL, error) {
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, newValidationError(fmt.Errorf("%w: %v", ErrInvalidURL, err))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, newValidationError(fmt.Errorf("%w: %q must use the http or https scheme", ErrInvalidURL, baseURL))
	}
	if u.Host == "" {
		return nil, newValidationError(fmt.Errorf("%w: %q has no host", ErrInvalidURL, baseURL))
	}
	return u, nil
}

// NewClient constructs a new CyborgDB client.
//
// If verifySSL is omitted, behavior matches the TS SDK:
//   - "http://" URLs -> verifySSL = false
//   - loopback hosts (localhost, 127.0.0.1, ::1) -> verifySSL = false
//   - otherwise -> verifySSL = true
//
// Usage:
//
//	NewClient(url, apiKey)        // auto-detect verifySSL
//	NewClient(url, apiKey, false) // force off
//	NewClient(url, apiKey, true)  // force on
func NewClient(baseURL, apiKey string, verifySSL ...bool) (*Client, error) {
	u, err := parseBaseURL(baseURL)
	if err != nil {
		return nil, err
	}

	// Explicit override wins; otherwise verify unless this is plain http or
	// a loopback host.
	v := true
	switch {
	case len(verifySSL) > 0:
		v = verifySSL[0]
	case u.Scheme == "http":
		v = false
	default:
		host := u.Hostname()
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			v = false
		}
	}

	internalClient, err := internal.NewClient(baseURL, apiKey, v)
	if err != nil {
		return nil, err
	}
	return &Client{internal: internalClient}, nil
}

// ListCollections returns the names of all encrypted collections.
//
// Parameters:
//   - ctx: Context for cancellation/timeouts
//
// Returns:
//   - []string: Collection names (empty slice if none)
//   - error: Any error encountered
func (c *Client) ListCollections(ctx context.Context) ([]string, error) {
	// Calls CollectionsAPI directly rather than c.internal.ListCollections:
	// the internal wrapper discards *APIResponse, and the status code lives
	// there.
	resp, apiResp, err := c.internal.APIClient.CollectionsAPI.ListCollections(ctx).Execute()
	if err != nil {
		return nil, fmt.Errorf("failed to list collections: %w", translateHTTPError(apiResp, err))
	}
	return resp.Collections, nil
}

// ListIndexes returns the names of all encrypted collections.
//
// Deprecated: Use ListCollections.
func (c *Client) ListIndexes(ctx context.Context) ([]string, error) {
	return c.ListCollections(ctx)
}

// CreateCollection creates a new encrypted collection (a DiskIVF index).
//
// At least one of params.EncryptionKey or params.KmsName must be supplied
// (ErrMissingKeyOrKMS otherwise). The service accepts exactly one of them:
//
//   - EncryptionKey only — the SDK supplies the 32-byte key; the service
//     records the collection as provider="none" and performs no KMS
//     round-trip. The same key must be re-supplied to LoadCollection.
//   - KmsName only — the service generates the key and wraps it under the
//     named kms.registry entry ("aws-kms" or "aws"); the SDK never sees the
//     plaintext key, and LoadCollection needs no key.
//
// Supplying both is forwarded as-is and rejected by the service with a 400, for
// every provider: the named slot already determines the key source, so an
// SDK-supplied key is contradictory. Note that "none" is not a registry slot
// type — the no-KMS path is reached by omitting KmsName, not by naming a
// "none" slot.
//
// Returns:
//   - *Collection: Handle for vector operations
//   - error: Any error encountered (ErrNilParams if params is nil;
//     ErrMissingKeyOrKMS if neither is set;
//     ErrInvalidKeyLength if EncryptionKey is set but not 32 bytes)
//
// Note: Store the encryption key securely; it cannot be recovered if lost.
// Creating with an existing name will fail.
func (c *Client) CreateCollection(
	ctx context.Context,
	params *CreateCollectionParams,
) (*Collection, error) {
	if params == nil {
		return nil, newValidationError(ErrNilParams)
	}
	if len(params.EncryptionKey) == 0 && params.KmsName == nil {
		return nil, newValidationError(ErrMissingKeyOrKMS)
	}

	keyHex, err := keyBytesToHex(params.EncryptionKey)
	if err != nil {
		return nil, err
	}

	name := params.CollectionName
	req := internal.CreateCollectionRequest{
		CollectionName: &name,
	}

	if keyHex != nil {
		req.EncryptionKey = *internal.NewNullableString(keyHex)
	}
	if params.KmsName != nil {
		req.KmsName = *internal.NewNullableString(params.KmsName)
	}

	if params.Dimension != nil {
		req.Dimension = *internal.NewNullableInt32(params.Dimension)
	}

	if params.Metric != nil {
		req.Metric = *internal.NewNullableString(params.Metric)
	}

	if params.EmbeddingModel != nil {
		req.EmbeddingModel = *internal.NewNullableString(params.EmbeddingModel)
	}

	if params.StoragePrecision != nil {
		req.StoragePrecision = *internal.NewNullableString(params.StoragePrecision)
	}

	if params.MetadataSchema != nil {
		req.MetadataSchema = params.MetadataSchema
	}

	if params.TextFields != nil {
		req.TextFields = params.TextFields
	}

	if params.Bm25K1 != nil {
		k1 := float32(*params.Bm25K1)
		req.Bm25K1 = *internal.NewNullableFloat32(&k1)
	}

	if params.Bm25B != nil {
		b := float32(*params.Bm25B)
		req.Bm25B = *internal.NewNullableFloat32(&b)
	}

	_, apiResp, err := c.internal.APIClient.CollectionsAPI.CreateCollection(ctx).
		CreateCollectionRequest(req).
		Execute()
	if err != nil {
		return nil, fmt.Errorf("failed to create collection: %w", translateHTTPError(apiResp, err))
	}

	return &Collection{
		collectionName: params.CollectionName,
		encryptionKey:  keyHex,
		client:         c.internal,
	}, nil
}

// CreateIndex creates a new encrypted collection from the former parameter
// struct, whose IndexName and IndexKey are CollectionName and EncryptionKey.
//
// Deprecated: Use CreateCollection.
func (c *Client) CreateIndex(
	ctx context.Context,
	params *CreateIndexParams,
) (*EncryptedIndex, error) {
	if params == nil {
		return nil, newValidationError(ErrNilParams)
	}
	return c.CreateCollection(ctx, params.collectionParams())
}

// LoadCollection loads an existing encrypted collection by name.
//
// encryptionKey is required for a collection created with one. For a
// KMS-backed collection the service resolves the key itself, so
// encryptionKey may be nil (or zero-length).
//
// Parameters:
//   - ctx: Context for cancellation/timeouts
//   - collectionName: Existing collection name
//   - encryptionKey: 32-byte encryption key, or nil for a KMS-backed collection
//
// Returns:
//   - *Collection: Handle for vector operations
//   - error: Any error encountered
func (c *Client) LoadCollection(ctx context.Context, collectionName string, encryptionKey []byte) (*Collection, error) {
	keyHex, err := keyBytesToHex(encryptionKey)
	if err != nil {
		return nil, err
	}

	var key internal.NullableString
	if keyHex != nil {
		key = *internal.NewNullableString(keyHex)
	}

	info, err := describeCollection(ctx, c.internal, collectionName, key)
	if err != nil {
		return nil, fmt.Errorf("failed to get collection info: %w", err)
	}

	return &Collection{
		collectionName: info.CollectionName,
		encryptionKey:  keyHex,
		client:         c.internal,
	}, nil
}

// LoadIndex loads an existing encrypted collection by name.
//
// Deprecated: Use LoadCollection, which takes the same arguments.
func (c *Client) LoadIndex(ctx context.Context, indexName string, indexKey []byte) (*EncryptedIndex, error) {
	return c.LoadCollection(ctx, indexName, indexKey)
}

// GetHealth checks the health status of the CyborgDB service.
//
// Useful for readiness/liveness checks and connectivity diagnostics.
//
// Parameters:
//   - ctx: Context for cancellation/timeouts
//
// Returns:
//   - map[string]string: Health status from the server
//   - error: Any error encountered
func (c *Client) GetHealth(ctx context.Context) (map[string]string, error) {
	// Calls ServiceAPI directly rather than c.internal.GetHealth, for the
	// same reason as ListCollections.
	health, apiResp, err := c.internal.APIClient.ServiceAPI.HealthCheck(ctx).Execute()
	if err != nil {
		return nil, fmt.Errorf("health check failed: %w", translateHTTPError(apiResp, err))
	}
	return health, nil
}

// GetTrainingStatus reports the service's training queue: which collections it
// is training or has queued for training, and whether its worker is running.
// Mirrors the Python SDK's get_training_status.
//
// Parameters:
//   - ctx: Context for cancellation/timeouts
//
// Returns:
//   - *TrainingStatus: The collections training and queued
//   - error: Any error encountered
func (c *Client) GetTrainingStatus(ctx context.Context) (*TrainingStatus, error) {
	status, err := getTrainingStatus(ctx, c.internal)
	if err != nil {
		return nil, fmt.Errorf("failed to get training status: %w", err)
	}
	return status, nil
}

// ListEmbeddingModels lists the embedding models the service can use for
// auto-embedding, in the order the service reports them. Mirrors the Python
// SDK's list_embedding_models.
//
// Parameters:
//   - ctx: Context for cancellation/timeouts
//
// Returns:
//   - []EmbeddingModel: The available models (empty slice if none)
//   - error: Any error encountered
func (c *Client) ListEmbeddingModels(ctx context.Context) ([]EmbeddingModel, error) {
	resp, apiResp, err := c.internal.APIClient.ServiceAPI.ListEmbeddingModels(ctx).Execute()
	if err != nil {
		return nil, fmt.Errorf("failed to list embedding models: %w", translateHTTPError(apiResp, err))
	}
	models := make([]EmbeddingModel, 0, len(resp.GetModels()))
	for _, m := range resp.GetModels() {
		models = append(models, EmbeddingModel{
			Name:         m.GetName(),
			Revision:     m.GetRevision(),
			Dimension:    m.GetDimension(),
			MaxSeqLength: m.GetMaxSeqLength(),
			Normalize:    m.GetNormalize(),
		})
	}
	return models, nil
}
