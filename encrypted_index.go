// encrypted_index.go provides the Collection type for encrypted vector operations.
// This file implements the main interface for working with encrypted collections,
// including CRUD operations, similarity search, and collection management.
package cyborgdb

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"unicode/utf8"

	"github.com/cyborginc/cyborgdb-go/internal"
)

const (
	// float32ByteSize is the number of bytes in a float32.
	float32ByteSize = 4

	// The fields Get can include; includeContents is the deprecated name
	// for includeDocument.
	includeDocument = "document"
	includeContents = "contents"
	includeVector   = "vector"
	includeMetadata = "metadata"
)

var (
	// ErrQueryVectorsInvalidType is returned when QueryParams contains invalid query vector types.
	// This occurs when query vectors are not properly formatted as []float32 or [][]float32.
	ErrQueryVectorsInvalidType = errors.New("queryVectors must be []float32 for single vector queries or [][]float32 for batch queries")

	// ErrMissingQueryInput is returned when no query input is provided in QueryParams.
	// At least one of QueryVector, BatchQueryVectors, or QueryDocument must be specified.
	ErrMissingQueryInput = errors.New("either queryVectors or queryDocument must be provided")

	// ErrUnexpectedTrainingStatus is returned when the training status response format is unexpected.
	ErrUnexpectedTrainingStatus = errors.New("unexpected training status response format")

	// ErrEmptyIDs is returned when IDs slice is empty.
	ErrEmptyIDs = errors.New("IDs cannot be empty")

	// ErrEmptyVectors is returned when vectors slice is empty.
	ErrEmptyVectors = errors.New("vectors cannot be empty")

	// ErrEmptyQueryVectors is returned when query vectors slice is empty.
	ErrEmptyQueryVectors = errors.New("queryVectors cannot be empty")

	// ErrInconsistentDimension is returned when a batch of vectors does not all
	// share the same dimension. Binary encoding assumes a uniform dimension.
	ErrInconsistentDimension = errors.New("all vectors must have the same dimension")

	// ErrIDsVectorsLengthMismatch is returned when IDs and vectors have different lengths.
	ErrIDsVectorsLengthMismatch = errors.New("IDs length must match vectors length")

	// ErrMetadataLengthMismatch is returned when metadata length doesn't match IDs length.
	ErrMetadataLengthMismatch = errors.New("metadata length must match IDs length")

	// ErrDocumentsLengthMismatch is returned when the number of documents
	// doesn't match the number of IDs.
	ErrDocumentsLengthMismatch = errors.New("documents length must match IDs length")

	// ErrContentsLengthMismatch is the former name of ErrDocumentsLengthMismatch.
	//
	// Deprecated: Use ErrDocumentsLengthMismatch, the same error.
	ErrContentsLengthMismatch = ErrDocumentsLengthMismatch

	// ErrDocumentNotUTF8 is returned when a document is not valid UTF-8.
	// Documents are UTF-8 text over the service, so other bytes cannot
	// round-trip.
	ErrDocumentNotUTF8 = errors.New("document must be valid UTF-8")

	// ErrContentsNotUTF8 is the former name of ErrDocumentNotUTF8.
	//
	// Deprecated: Use ErrDocumentNotUTF8, the same error.
	ErrContentsNotUTF8 = ErrDocumentNotUTF8

	// ErrDocumentAndContents is returned when a deprecated name is set
	// together with its replacement: VectorItem's Contents with Document,
	// BinaryUpsertParams' Contents with Documents, or QueryParams'
	// QueryContents with QueryDocument. Set only the new one. A VectorItem
	// whose Contents and Document hold the same text is accepted.
	ErrDocumentAndContents = errors.New("the deprecated contents field is set together with its replacement document; set only the document")

	// ErrUnsupportedUpsertType is returned when Upsert receives an unsupported input type.
	ErrUnsupportedUpsertType = errors.New("unsupported upsert input type")

	// ErrUnsupportedQueryType is returned when Query receives an unsupported params type.
	ErrUnsupportedQueryType = errors.New("unsupported query input type")
)

// Collection provides a handle for performing operations on an encrypted collection.
//
// This type encapsulates all the information needed to interact with a specific
// collection, including authentication credentials. It provides methods for:
//
//   - Vector operations: Upsert, Query, Get, Delete
//   - Collection management: Train, DeleteCollection, ListIDs
//   - Metadata access: GetCollectionName, Describe, GetNumVectors, IsTrained
//
// All vector data is encrypted end-to-end using the provided encryption key
// (or, for a KMS-backed collection, resolved server-side from its KMS).
//
// Instances should be created via Client.CreateCollection() or
// Client.LoadCollection().
type Collection struct {
	// collectionName is the unique identifier for this collection
	collectionName string

	// encryptionKey is the hex-encoded encryption key for end-to-end
	// encryption. nil for a KMS-backed collection, where the service
	// resolves the key itself.
	encryptionKey *string

	// client provides access to the underlying API client
	client *internal.Client
}

// EncryptedIndex is the former name of Collection.
//
// Deprecated: Use Collection.
type EncryptedIndex = Collection

// encryptionKeyField builds the NullableString EncryptionKey field expected
// by the generated request models. Returns the unset zero value when this
// collection has no SDK-held key (KMS-backed), which serializes as "field
// omitted" and lets the service resolve the key.
func (e *Collection) encryptionKeyField() internal.NullableString {
	if e.encryptionKey == nil {
		return internal.NullableString{}
	}
	return *internal.NewNullableString(e.encryptionKey)
}

// describeCollection calls the describe endpoint for collectionName. key
// carries the NullableString EncryptionKey (unset for a KMS-backed
// collection). Callers add their own error context.
func describeCollection(ctx context.Context, client *internal.Client, collectionName string, key internal.NullableString) (*internal.CollectionInfo, error) {
	req := internal.CollectionOperationRequest{CollectionName: &collectionName, EncryptionKey: key}
	resp, httpResp, err := client.APIClient.CollectionsAPI.DescribeCollection(ctx).
		CollectionOperationRequest(req).
		Execute()
	return resp, translateHTTPError(httpResp, err)
}

// getTrainingStatus calls the training-status endpoint. TrainingIndexes
// repeats TrainingCollections under its deprecated name. Callers add their
// own error context.
func getTrainingStatus(ctx context.Context, client *internal.Client) (*TrainingStatus, error) {
	resp, httpResp, err := client.APIClient.CollectionsAPI.GetTrainingStatus(ctx).Execute()
	if err != nil {
		return nil, translateHTTPError(httpResp, err)
	}
	training := resp.GetTrainingCollections()
	if training == nil {
		training = []string{}
	}
	queued := resp.GetQueuedCollections()
	if queued == nil {
		queued = []string{}
	}
	return &TrainingStatus{
		TrainingCollections: training,
		QueuedCollections:   queued,
		CurrentlyTraining:   resp.GetCurrentlyTraining(),
		WorkerRunning:       resp.GetWorkerRunning(),
		TrainingIndexes:     append([]string{}, training...),
	}, nil
}

// nullableQueryOpts converts the optional TopK/NProbes/Greedy query knobs into
// the Nullable trio shared by QueryRequest (single or batch) and
// BinaryQueryRequest. A zero TopK is left unset so the server applies its
// default; nil NProbes/Greedy are likewise left unset.
func nullableQueryOpts(topK int32, nProbes *int32, greedy *bool) (internal.NullableInt32, internal.NullableInt32, internal.NullableBool) {
	var nTopK, nNProbes internal.NullableInt32
	var nGreedy internal.NullableBool
	if topK != 0 {
		nTopK = *internal.NewNullableInt32(&topK)
	}
	if nProbes != nil {
		nNProbes = *internal.NewNullableInt32(nProbes)
	}
	if greedy != nil {
		nGreedy = *internal.NewNullableBool(greedy)
	}
	return nTopK, nNProbes, nGreedy
}

// hybridNullables holds the BM25/hybrid text-leg knobs converted into the
// Nullable/slice wire types shared by QueryRequest (single or batch) and
// BinaryQueryRequest. Each unset knob stays at its Nullable zero value, which
// serializes as "field omitted" — so a collection without full-text fields keeps
// seeing text-free requests.
type hybridNullables struct {
	Text             internal.NullableString
	TextFields       []string
	TextFieldWeights []float32
	RequireAllTerms  internal.NullableBool
	Alpha            internal.NullableFloat32
	RrfK             internal.NullableFloat32
	WindowMult       internal.NullableInt32
}

// buildHybrid converts the optional hybrid text-leg knobs (shared by
// QueryParams and BinaryQueryParams) into their wire form. Alpha/RrfK/Bm25 are
// float64 in the public API for ergonomics but float32 on the wire.
func buildHybrid(text *string, textFields []string, textFieldWeights []float32, requireAllTerms *bool, alpha, rrfK *float64, windowMult *int32) hybridNullables {
	h := hybridNullables{TextFields: textFields, TextFieldWeights: textFieldWeights}
	if text != nil {
		h.Text = *internal.NewNullableString(text)
	}
	if requireAllTerms != nil {
		h.RequireAllTerms = *internal.NewNullableBool(requireAllTerms)
	}
	if alpha != nil {
		a := float32(*alpha)
		h.Alpha = *internal.NewNullableFloat32(&a)
	}
	if rrfK != nil {
		r := float32(*rrfK)
		h.RrfK = *internal.NewNullableFloat32(&r)
	}
	if windowMult != nil {
		h.WindowMult = *internal.NewNullableInt32(windowMult)
	}
	return h
}

// encodeVectorBatch base64-encodes a batch of equal-length vectors and returns
// the encoding together with the shared dimension. Ragged batches yield
// ErrInconsistentDimension (from vectorsToBase64).
func encodeVectorBatch(vectors [][]float32) (string, int32, error) {
	b64, err := vectorsToBase64(vectors)
	if err != nil {
		return "", 0, err
	}
	if len(vectors) == 0 {
		return b64, 0, nil
	}
	return b64, int32(len(vectors[0])), nil
}

// GetCollectionName returns the unique name of this collection.
//
// This is a cached value that doesn't require an API call.
//
// Returns:
//   - string: The collection name as specified during creation
func (e *Collection) GetCollectionName() string { return e.collectionName }

// GetIndexName returns the unique name of this collection.
//
// Deprecated: Use GetCollectionName.
func (e *Collection) GetIndexName() string { return e.collectionName }

// IsTrained checks whether this collection has been optimized through training.
//
// This method calls the describe endpoint to get the current training status,
// matching the behavior of the Python and JavaScript SDKs.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//
// Returns:
//   - bool: true if the collection has been trained, false otherwise
//   - error: Any error encountered during the status check
func (e *Collection) IsTrained(ctx context.Context) (bool, error) {
	resp, err := describeCollection(ctx, e.client, e.collectionName, e.encryptionKeyField())
	if err != nil {
		return false, fmt.Errorf("failed to get collection training status: %w", err)
	}
	return resp.GetIsTrained(), nil
}

// IsTraining queries the server to check whether this collection is currently being
// trained (e.g. by an auto-training trigger). It reflects live server state on
// every call and holds no cached status, matching the Python SDK's is_training.
//
// Returns:
//   - bool: true if the collection is currently being trained, false otherwise
//   - error: Any error encountered during the status check
func (e *Collection) IsTraining(ctx context.Context) (bool, error) {
	status, err := getTrainingStatus(ctx, e.client)
	if err != nil {
		return false, fmt.Errorf("failed to get training status: %w", err)
	}

	for _, name := range status.TrainingCollections {
		if name == e.collectionName {
			return true, nil
		}
	}
	return false, nil
}

// Dimension returns the vector dimensionality of this collection.
//
// The value is 0 if the collection was created without an explicit dimension and
// the first upsert hasn't happened yet; otherwise it is the real dimension.
// Each call queries the describe endpoint for live state.
//
// Returns:
//   - int32: The vector dimension
//   - error: Any error encountered during the lookup
func (e *Collection) Dimension(ctx context.Context) (int32, error) {
	resp, err := describeCollection(ctx, e.client, e.collectionName, e.encryptionKeyField())
	if err != nil {
		return 0, fmt.Errorf("failed to get collection dimension: %w", err)
	}
	return resp.GetDimension(), nil
}

// Metric returns the distance metric used by this collection
// ("euclidean", "cosine", or "squared_euclidean").
//
// Each call queries the describe endpoint for live state.
//
// Returns:
//   - string: The distance metric
//   - error: Any error encountered during the lookup
func (e *Collection) Metric(ctx context.Context) (string, error) {
	resp, err := describeCollection(ctx, e.client, e.collectionName, e.encryptionKeyField())
	if err != nil {
		return "", fmt.Errorf("failed to get collection metric: %w", err)
	}
	return resp.GetMetric(), nil
}

// NLists returns the number of inverted lists for this collection.
//
// The value is 1 for untrained collections and the trained cluster count after
// Train. Each call queries the describe endpoint so post-training callers see
// the updated value.
//
// Returns:
//   - int32: The number of inverted lists
//   - error: Any error encountered during the lookup
func (e *Collection) NLists(ctx context.Context) (int32, error) {
	resp, err := describeCollection(ctx, e.client, e.collectionName, e.encryptionKeyField())
	if err != nil {
		return 0, fmt.Errorf("failed to get collection n_lists: %w", err)
	}
	return resp.GetNLists(), nil
}

// MetadataSchema returns the per-field metadata indexing policy recorded at
// create time, keyed by field name. Empty when the collection uses the default
// index-everything posture, or when the service predates the feature.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//
// Returns:
//   - map[string]MetadataFieldPolicy: The recorded policy, never nil
//   - error: Any error encountered during the operation
func (e *Collection) MetadataSchema(ctx context.Context) (map[string]MetadataFieldPolicy, error) {
	resp, err := describeCollection(ctx, e.client, e.collectionName, e.encryptionKeyField())
	if err != nil {
		return nil, fmt.Errorf("failed to get collection metadata_schema: %w", err)
	}
	schema := resp.GetMetadataSchema()
	if schema == nil {
		schema = map[string]MetadataFieldPolicy{}
	}
	return schema, nil
}

// BM25 returns the BM25 scorer config the collection reports back — the K1/B tuning
// parameters and the AnalyzerVersion — or nil when the collection has no full-text
// field. BM25 is opt-in and derived: a collection with at least one FullText field
// (see CreateCollectionParams.TextFields) reports a config; one with none reports
// nil. Mirrors the Python SDK's bm25 property.
//
// Each call queries the describe endpoint for live state.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//
// Returns:
//   - *BM25Config: The scorer config, or nil when BM25 is not configured
//   - error: Any error encountered during the lookup
func (e *Collection) BM25(ctx context.Context) (*BM25Config, error) {
	resp, err := describeCollection(ctx, e.client, e.collectionName, e.encryptionKeyField())
	if err != nil {
		return nil, fmt.Errorf("failed to get collection bm25 config: %w", err)
	}
	config, ok := resp.GetBm25Ok()
	if !ok || config == nil {
		return nil, nil
	}
	return config, nil
}

// Describe returns this collection's configuration and state in one call: name,
// type, dimension, metric, storage precision, n_lists, training state,
// metadata schema, BM25 config, and embedding model. Mirrors the Python SDK's
// describe.
//
// The result has no IsTrained field; TrainingState carries that and more. Use
// IsTrained for the boolean.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//
// Returns:
//   - *CollectionDescription: The collection's description; EmbeddingModel and BM25 are
//     nil when the collection has none, and MetadataSchema is never nil
//   - error: Any error encountered during the lookup
func (e *Collection) Describe(ctx context.Context) (*CollectionDescription, error) {
	resp, err := describeCollection(ctx, e.client, e.collectionName, e.encryptionKeyField())
	if err != nil {
		return nil, fmt.Errorf("failed to describe collection: %w", err)
	}
	return describeResponse(resp), nil
}

// describeResponse converts the describe endpoint's response into the public
// CollectionDescription, so generated models never leak out of the wrapper.
func describeResponse(resp *internal.CollectionInfo) *CollectionDescription {
	schema := resp.GetMetadataSchema()
	if schema == nil {
		schema = map[string]MetadataFieldPolicy{}
	}
	described := &CollectionDescription{
		CollectionName:   resp.GetCollectionName(),
		IndexName:        resp.GetCollectionName(),
		IndexType:        resp.GetIndexType(),
		Dimension:        resp.GetDimension(),
		Metric:           resp.GetMetric(),
		StoragePrecision: resp.GetStoragePrecision(),
		NLists:           resp.GetNLists(),
		TrainingState:    resp.GetTrainingState(),
		MetadataSchema:   schema,
	}
	if config, ok := resp.GetBm25Ok(); ok && config != nil {
		described.BM25 = config
	}
	if model := resp.GetEmbeddingModel(); model != "" {
		described.EmbeddingModel = &model
	}
	return described
}

// GetNumVectors returns the number of vectors stored in this collection. Mirrors the
// Python SDK's get_num_vectors.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//
// Returns:
//   - int32: The vector count
//   - error: Any error encountered during the lookup
func (e *Collection) GetNumVectors(ctx context.Context) (int32, error) {
	req := internal.CollectionOperationRequest{CollectionName: &e.collectionName, EncryptionKey: e.encryptionKeyField()}
	resp, httpResp, err := e.client.APIClient.VectorsAPI.NumVectors(ctx).
		CollectionOperationRequest(req).
		Execute()
	if err != nil {
		return 0, fmt.Errorf("failed to get number of vectors: %w", translateHTTPError(httpResp, err))
	}
	return resp.GetResult(), nil
}

// CreateUser mints a user API key scoped to this collection.
//
// permissions must be a non-empty subset of {"read", "write"}. The grant is
// enforced cryptographically by the service, not by a checked policy field.
//
// The returned CreatedUser.APIKey is provided exactly once and is never stored
// by the service — capture it now, it cannot be recovered. The new user
// authenticates by passing it as the apiKey to NewClient and needs no encryption
// key of their own.
//
// Requires the client to be using the collection's root key.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - permissions: Non-empty subset of {"read", "write"}
//
// Returns:
//   - *CreatedUser: The new user's ID and one-time API key
//   - error: Any error encountered (e.g. not using the root key, or invalid permissions)
func (e *Collection) CreateUser(ctx context.Context, permissions []string) (*CreatedUser, error) {
	// A collection created with an encryption key: the service needs the key
	// to unwrap the root DEK and re-wrap it under the new user's key. Like
	// ListUsers and DeleteUser it travels in X-Encryption-Key, never the body.
	// A KMS-backed collection resolves it server-side, so the header is left
	// off.
	request := e.client.APIClient.UsersAPI.CreateUser(ctx, e.collectionName).
		CreateUserRequest(internal.CreateUserRequest{Permissions: permissions})
	if e.encryptionKey != nil {
		request = request.XEncryptionKey(*e.encryptionKey)
	}
	resp, httpResp, err := request.Execute()
	if err != nil {
		return nil, fmt.Errorf("failed to create user: %w", translateHTTPError(httpResp, err))
	}
	return &CreatedUser{UserID: resp.GetUserId(), APIKey: resp.GetApiKey()}, nil
}

// ListUsers lists the users provisioned for this collection.
//
// Permissions are derived from which wrapped keys exist for each user (the
// cryptographic source of truth), not a stored field. Requires the client to
// be using the collection's root key.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//
// Returns:
//   - []UserInfo: The collection's users and their permissions
//   - error: Any error encountered (e.g. not using the root key)
func (e *Collection) ListUsers(ctx context.Context) ([]UserInfo, error) {
	request := e.client.APIClient.UsersAPI.ListUsers(ctx, e.collectionName)
	if e.encryptionKey != nil {
		request = request.XEncryptionKey(*e.encryptionKey)
	}
	resp, httpResp, err := request.Execute()
	if err != nil {
		return nil, fmt.Errorf("failed to list users: %w", translateHTTPError(httpResp, err))
	}
	users := make([]UserInfo, 0, len(resp.GetUsers()))
	for _, u := range resp.GetUsers() {
		users = append(users, UserInfo{UserID: u.GetUserId(), Permissions: u.GetPermissions()})
	}
	return users, nil
}

// DeleteUser revokes a user, erasing their wrapped keys for this collection.
//
// After this returns, the user's API key is rejected on the next request — the
// service can no longer unwrap any key for them. Requires the client to be
// using the collection's root key.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - userID: The hex user_id returned by CreateUser (also surfaced by ListUsers)
//
// Returns:
//   - error: Any error encountered during deletion
func (e *Collection) DeleteUser(ctx context.Context, userID string) error {
	request := e.client.APIClient.UsersAPI.DeleteUser(ctx, e.collectionName, userID)
	if e.encryptionKey != nil {
		request = request.XEncryptionKey(*e.encryptionKey)
	}
	httpResp, err := request.Execute()
	if err != nil {
		return fmt.Errorf("failed to delete user: %w", translateHTTPError(httpResp, err))
	}
	return nil
}

// Upsert inserts new vectors or updates existing ones in the collection.
//
// Vector data is encrypted end-to-end before transmission. If a vector ID
// already exists, it will be updated with the new vector data and metadata.
// This operation is idempotent.
//
// The input type determines the format used:
//   - VectorItems ([]VectorItem): Standard JSON format, suitable for small batches
//   - BinaryUpsertParams: Binary format, more efficient for large batches
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - input: Either VectorItems or BinaryUpsertParams
//
// Returns:
//   - error: Any error encountered during the operation
//
// Example with VectorItems:
//
//	items := VectorItems{
//		{Id: "doc1", Vector: []float32{0.1, 0.2, 0.3}, Metadata: map[string]interface{}{"type": "document"}},
//		{Id: "doc2", Vector: []float32{0.4, 0.5, 0.6}},
//	}
//	err := collection.Upsert(ctx, items)
//
// Example with BinaryUpsertParams:
//
//	params := BinaryUpsertParams{
//		IDs:     []string{"doc1", "doc2"},
//		Vectors: [][]float32{{0.1, 0.2, 0.3}, {0.4, 0.5, 0.6}},
//	}
//	err := collection.Upsert(ctx, params)
func (e *Collection) Upsert(ctx context.Context, input UpsertInput) error {
	switch v := input.(type) {
	case VectorItems:
		return e.upsertItems(ctx, v)
	case BinaryUpsertParams:
		return e.upsertBinary(ctx, v)
	default:
		// This should never happen due to the sealed interface.
		return newValidationError(ErrUnsupportedUpsertType)
	}
}

// upsertItems handles standard JSON format upserts.
func (e *Collection) upsertItems(ctx context.Context, items VectorItems) error {
	wire := make([]internal.VectorItem, len(items))
	for i, item := range items {
		// Check every Contents field that is set, not only the one toWire
		// sends: when both are set Bytes win, and an invalid String must not
		// slip past.
		if c := item.Contents.Get(); c != nil &&
			((c.Bytes != nil && !utf8.Valid(*c.Bytes)) || (c.String != nil && !utf8.ValidString(*c.String))) {
			return newValidationError(fmt.Errorf("%w: item %d (id %q)", ErrDocumentNotUTF8, i, item.Id))
		}
		item.Metadata = coerceMapDatetimes(item.Metadata)
		w, err := item.toWire()
		if err != nil {
			// Wrap what toWire reports, so a new kind of conversion failure
			// keeps its own sentinel instead of being called a UTF-8 one.
			return newValidationError(fmt.Errorf("%w: item %d (id %q)", err, i, item.Id))
		}
		wire[i] = w
	}
	req := internal.UpsertRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
		Items:          wire,
	}
	_, httpResp, err := e.client.APIClient.VectorsAPI.UpsertVectors(ctx).
		UpsertRequest(req).
		Execute()
	return translateHTTPError(httpResp, err)
}

// UpsertVectors inserts vectors using separate ID and vector arrays.
//
// This method automatically uses binary format for efficient transfer when
// vectors are provided as a 2D slice. This is more efficient than regular
// Upsert for large batches.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - ids: Slice of unique identifiers for each vector
//   - vectors: 2D slice of float32 vectors, shape [n_vectors][dimension]
//   - metadata: Optional metadata for each vector (can be nil)
//
// Returns:
//   - error: Any error encountered during the operation
//
// Example:
//
//	ids := []string{"doc1", "doc2", "doc3"}
//	vectors := [][]float32{
//		{0.1, 0.2, 0.3},
//		{0.4, 0.5, 0.6},
//		{0.7, 0.8, 0.9},
//	}
//	err := collection.UpsertVectors(ctx, ids, vectors, nil)
func (e *Collection) UpsertVectors(ctx context.Context, ids []string, vectors [][]float32, metadata []map[string]interface{}) error {
	// Use binary format for efficiency
	params := BinaryUpsertParams{
		IDs:      ids,
		Vectors:  vectors,
		Metadata: metadata,
	}
	return e.upsertBinary(ctx, params)
}

// Query performs similarity search to find the nearest neighbors to query vector(s).
//
// The input type determines the query format:
//   - QueryParams: Standard format supporting single vector, batch vectors, or content queries
//   - BinaryQueryParams: Binary format, more efficient for large batch queries
//
// QueryParams supports:
//   - Single vector query: Set QueryParams.QueryVector
//   - Batch vector query: Set QueryParams.BatchQueryVectors
//   - Text query: Set QueryParams.QueryDocument (the collection needs an embedding model)
//
// The search uses the distance metric specified when the collection was created.
// Results are ordered by similarity (closest first) and can be filtered
// by metadata using the Filters parameter.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - input: Either QueryParams or BinaryQueryParams
//
// Returns:
//   - *QueryResponse: Search results with IDs, distances, and requested fields
//   - error: Any error encountered during the search
//
// Example with QueryParams:
//
//	params := QueryParams{
//		QueryVector: []float32{0.1, 0.2, 0.3},
//		TopK: 10,
//		Include: []string{"metadata"},
//		Filters: map[string]interface{}{"category": "document"},
//	}
//	results, err := collection.Query(ctx, params)
//
// Example with BinaryQueryParams:
//
//	params := BinaryQueryParams{
//		QueryVectors: [][]float32{{0.1, 0.2, 0.3}, {0.4, 0.5, 0.6}},
//		TopK: 10,
//	}
//	results, err := collection.Query(ctx, params)
func (e *Collection) Query(ctx context.Context, input QueryInput) (*QueryResponse, error) {
	switch v := input.(type) {
	case QueryParams:
		return e.queryParams(ctx, v)
	case BinaryQueryParams:
		return e.queryBinary(ctx, v)
	default:
		// This should never happen due to the sealed interface.
		return nil, newValidationError(ErrUnsupportedQueryType)
	}
}

// queryParams handles standard format queries.
func (e *Collection) queryParams(ctx context.Context, params QueryParams) (*QueryResponse, error) {
	queryDocument := params.QueryDocument
	if params.QueryContents != nil {
		if queryDocument != nil {
			return nil, newValidationError(fmt.Errorf("%w: QueryContents and QueryDocument", ErrDocumentAndContents))
		}
		queryDocument = params.QueryContents
	}
	h := buildHybrid(params.Text, params.TextFields, params.TextFieldWeights, params.RequireAllTerms, params.Alpha, params.RrfK, params.WindowMult)

	// One request type carries both shapes: query_vectors is a single vector
	// or a batch of them. For binary format with large batches, use
	// BinaryQueryParams instead.
	req := internal.QueryRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
		Filters:        coerceMapDatetimes(params.Filters),
		Include:        params.Include,
	}

	switch {
	case len(params.BatchQueryVectors) > 0:
		batch := params.BatchQueryVectors
		req.QueryVectors = *internal.NewNullableQueryRequestQueryVectors(
			&internal.QueryRequestQueryVectors{ArrayOfArrayOfFloat32: &batch})
	case params.QueryVector != nil:
		vector := params.QueryVector
		req.QueryVectors = *internal.NewNullableQueryRequestQueryVectors(
			&internal.QueryRequestQueryVectors{ArrayOfFloat32: &vector})
	}

	// Handle nullable fields
	if queryDocument != nil {
		req.QueryDocument = *internal.NewNullableString(queryDocument)
	}

	req.TopK, req.NProbes, req.Greedy = nullableQueryOpts(params.TopK, params.NProbes, params.Greedy)
	if params.RerankMult != nil {
		req.RerankMult = *internal.NewNullableInt32(params.RerankMult)
	}
	req.Text, req.TextFields, req.TextFieldWeights = h.Text, h.TextFields, h.TextFieldWeights
	req.RequireAllTerms, req.Alpha, req.RrfK, req.WindowMult = h.RequireAllTerms, h.Alpha, h.RrfK, h.WindowMult

	result, httpResp, err := e.client.APIClient.VectorsAPI.QueryVectors(ctx).
		QueryRequest(req).
		Execute()
	return result, translateHTTPError(httpResp, err)
}

// Get retrieves specific vectors from the collection by their IDs.
//
// This method allows efficient retrieval of vectors and their metadata
// without performing similarity search. Useful for reconstructing original
// data or examining specific vectors.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - ids: Slice of vector IDs to retrieve
//   - include: Fields to include in response. Allowed values: "vector",
//     "document", "metadata"; "contents" is the deprecated name for
//     "document". Any other value is rejected by the server with a 422. Nil
//     returns all three; an empty, non-nil slice returns only IDs.
//
// Returns:
//   - *GetResponse: Retrieved vectors with requested fields
//   - error: Any error encountered, including IDs not found
//
// Example:
//
//	ids := []string{"doc1", "doc2", "doc3"}
//	include := []string{"vector", "metadata"}
//	results, err := collection.Get(ctx, ids, include)
func (e *Collection) Get(ctx context.Context, ids []string, include []string) (*GetResponse, error) {
	req := internal.GetRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
		Ids:            ids,
		Include:        getInclude(include),
	}
	result, httpResp, err := e.client.APIClient.VectorsAPI.GetVectors(ctx).
		GetRequest(req).
		Execute()
	if err != nil {
		return nil, translateHTTPError(httpResp, err)
	}
	return result, nil
}

// getInclude is Get's include as the request sends it: nil becomes every
// field, and the deprecated "contents" becomes "document", without
// duplicates. An empty, non-nil slice stays empty (IDs only).
func getInclude(include []string) []string {
	if include == nil {
		return []string{includeVector, includeDocument, includeMetadata}
	}
	sent := make([]string, 0, len(include))
	seen := make(map[string]bool, len(include))
	for _, field := range include {
		if field == includeContents {
			field = includeDocument
		}
		if !seen[field] {
			seen[field] = true
			sent = append(sent, field)
		}
	}
	return sent
}

// Delete removes vectors from the collection by their IDs.
//
// This operation is irreversible. Deleted vectors are permanently removed
// from the collection and cannot be recovered. The operation succeeds even if
// some IDs don't exist in the collection.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - ids: Slice of vector IDs to delete
//
// Returns:
//   - error: Any error encountered during deletion
//
// Example:
//
//	ids := []string{"doc1", "doc2"}
//	err := collection.Delete(ctx, ids)
func (e *Collection) Delete(ctx context.Context, ids []string) error {
	req := internal.DeleteRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
		Ids:            ids,
	}
	_, httpResp, err := e.client.APIClient.VectorsAPI.DeleteVectors(ctx).
		DeleteRequest(req).
		Execute()
	return translateHTTPError(httpResp, err)
}

// Train optimizes the collection for better query performance and accuracy.
//
// Training analyzes the existing vectors to build internal data structures
// that accelerate similarity search. This process can significantly improve
// query speed and accuracy, especially for large datasets.
//
// Training is typically performed after upserting a substantial number of
// vectors. The collection remains usable during training, but performance may
// be suboptimal until training completes.
//
// All parameters are optional with sensible defaults. Use IsTrained or
// IsTraining to observe training state, which is read live from the
// server.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts (training can take time)
//   - params: TrainParams specifying training options like batch size and iterations
//
// Returns:
//   - error: Any error encountered during training
//
// Example:
//
//	params := TrainParams{
//		BatchSize: &[]int32{1024}[0],  // Process 1024 vectors per batch
//		MaxIters: &[]int32{200}[0],   // Allow up to 200 iterations
//	}
//	err := collection.Train(ctx, params)
func (e *Collection) Train(ctx context.Context, params TrainParams) error {
	// Create request with required fields
	req := internal.TrainRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
	}

	// Set optional fields only if provided by the caller
	// Let the server handle default values

	if params.BatchSize != nil {
		req.BatchSize = *internal.NewNullableInt32(params.BatchSize)
	}

	if params.MaxIters != nil {
		req.MaxIters = *internal.NewNullableInt32(params.MaxIters)
	}

	if params.Tolerance != nil {
		tolerance := float32(*params.Tolerance)
		req.Tolerance = *internal.NewNullableFloat32(&tolerance)
	}

	if params.MaxMemory != nil {
		req.MaxMemory = *internal.NewNullableInt32(params.MaxMemory)
	}

	if params.NLists != nil {
		req.NLists = *internal.NewNullableInt32(params.NLists)
	}

	_, httpResp, err := e.client.APIClient.CollectionsAPI.TrainCollection(ctx).
		TrainRequest(req).
		Execute()
	return translateHTTPError(httpResp, err)
}

// DeleteCollection permanently destroys this collection and all its data.
//
// This operation is irreversible and will delete all vectors, metadata,
// and index structures. The collection cannot be recovered after deletion.
// The Collection handle becomes invalid after this operation.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//
// Returns:
//   - error: Any error encountered during deletion
//
// Warning: This operation cannot be undone. Ensure you have backups if needed.
//
// Example:
//
//	err := collection.DeleteCollection(ctx)
//	// collection is now invalid and should not be used
func (e *Collection) DeleteCollection(ctx context.Context) error {
	req := internal.CollectionOperationRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
	}
	_, httpResp, err := e.client.APIClient.CollectionsAPI.DeleteCollection(ctx).
		CollectionOperationRequest(req).
		Execute()
	return translateHTTPError(httpResp, err)
}

// DeleteIndex permanently destroys this collection and all its data.
//
// Deprecated: Use DeleteCollection.
func (e *Collection) DeleteIndex(ctx context.Context) error {
	return e.DeleteCollection(ctx)
}

// ListIDs retrieves all vector IDs currently stored in the collection.
//
// This method provides a way to enumerate all vectors without retrieving
// their actual vector data or metadata. Useful for administrative tasks,
// data exploration, or building processing pipelines.
//
// For large collections, this operation may take considerable time and return
// a large response. Consider implementing pagination if needed.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//
// Returns:
//   - *ListIDsResponse: Contains all vector IDs
//   - error: Any error encountered during the operation
//
// Example:
//
//	response, err := collection.ListIDs(ctx)
//	if err == nil {
//		fmt.Printf("Collection contains %d vectors\n", len(response.Ids))
//		for _, id := range response.Ids {
//			fmt.Printf("Vector ID: %s\n", id)
//		}
//	}
//
// QueryMetadata finds items by metadata alone — no query vector, no distances.
//
// The filter is resolved entirely from the encrypted metadata index, so this
// works on untrained collections and never decrypts vectors. It is also the one
// read path where the collection's per-field MetadataSchema is enforced instead of
// merely steering performance: $regex/$contains need a pattern field, and a
// Filterable=false field cannot be filtered on. Both return an error — run the
// same filter through Query with a vector if you need those.
//
// Passing params.Text adds a BM25 full-text leg (requires a collection with at
// least one full-text field). Results are then ranked by relevance and each
// row in the response's Results carries a Score, in descending order; Filters
// given alongside act as a pre-filter, and OrderBy is not supported with Text.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - params: Filters, plus optional TopK / OrderBy / Ascending, or the Text
//     (BM25) knobs
//
// Returns:
//   - *QueryMetadataResponse: Matching items (Results) and their IDs
//   - error: Any error encountered, including a filter the collection cannot resolve
//
// Example:
//
//	res, err := collection.QueryMetadata(ctx, cyborgdb.QueryMetadataParams{
//		Filters:   map[string]interface{}{"title": map[string]interface{}{"$regex": "^intro"}},
//		OrderBy:   "rank",
//		Ascending: cyborgdb.Bool(false), // nil sorts ascending
//		TopK:      10,
//	})
func (e *Collection) QueryMetadata(ctx context.Context, params QueryMetadataParams) (*QueryMetadataResponse, error) {
	filters := coerceMapDatetimes(params.Filters)
	if filters == nil {
		filters = map[string]interface{}{}
	}

	req := internal.QueryMetadataRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
		Filters:        filters,
		Ascending:      params.Ascending,
	}
	// TopK and OrderBy are optional on the wire; sending their zero values
	// would mean "return nothing" and "sort by the empty field name".
	if params.TopK > 0 {
		req.TopK = *internal.NewNullableInt32(&params.TopK)
	}
	if params.OrderBy != "" {
		// order_by is an anyOf(str, {field: 1|-1}); a plain field name is the
		// string arm, with direction carried by Ascending.
		orderBy := params.OrderBy
		req.OrderBy = *internal.NewNullableQueryMetadataRequestOrderBy(&internal.QueryMetadataRequestOrderBy{String: &orderBy})
	}

	// BM25 full-text leg: ranks matches by relevance and populates a Score on
	// each returned row. Unset knobs stay at their Nullable zero value (omitted).
	if params.Text != nil {
		req.Text = *internal.NewNullableString(params.Text)
	}
	req.TextFields = params.TextFields
	req.TextFieldWeights = params.TextFieldWeights
	if params.RequireAllTerms != nil {
		req.RequireAllTerms = *internal.NewNullableBool(params.RequireAllTerms)
	}

	result, httpResp, err := e.client.APIClient.VectorsAPI.QueryMetadata(ctx).
		QueryMetadataRequest(req).
		Execute()
	return result, translateHTTPError(httpResp, err)
}

func (e *Collection) ListIDs(ctx context.Context) (*ListIDsResponse, error) {
	req := internal.ListIDsRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
	}
	result, httpResp, err := e.client.APIClient.VectorsAPI.ListIds(ctx).
		ListIDsRequest(req).
		Execute()
	return result, translateHTTPError(httpResp, err)
}

// vectorsToBase64 converts a 2D slice of float32 vectors to a base64-encoded string.
// The vectors are flattened and encoded as little-endian float32 bytes.
//
// All vectors must share the same dimension (that of vectors[0]); the flattened
// buffer is sized from it, so a ragged batch would otherwise overflow the buffer
// or silently disagree with the Dimension declared on the wire. A mismatch
// returns ErrInconsistentDimension.
func vectorsToBase64(vectors [][]float32) (string, error) {
	if len(vectors) == 0 {
		return "", nil
	}

	// Calculate total number of floats
	numVectors := len(vectors)
	dimension := len(vectors[0])

	// Reject ragged batches before sizing the buffer.
	for i, vec := range vectors {
		if len(vec) != dimension {
			return "", newValidationError(fmt.Errorf("%w: vector %d has dimension %d, expected %d", ErrInconsistentDimension, i, len(vec), dimension))
		}
	}

	totalFloats := numVectors * dimension

	// Create byte buffer (float32ByteSize bytes per float32)
	buf := make([]byte, totalFloats*float32ByteSize)

	// Convert each float32 to little-endian bytes
	offset := 0
	for _, vec := range vectors {
		for _, val := range vec {
			binary.LittleEndian.PutUint32(buf[offset:], math.Float32bits(val))
			offset += float32ByteSize
		}
	}

	return base64.StdEncoding.EncodeToString(buf), nil
}

// UpsertBinary inserts new vectors or updates existing ones using binary format.
//
// This method is more efficient than regular Upsert for large batches as vectors
// are sent as base64-encoded binary data instead of JSON arrays. This reduces
// payload size and improves performance for large datasets.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - params: BinaryUpsertParams containing IDs, vectors, and optional metadata
//
// Returns:
//   - error: Any error encountered during the operation
//
// Example:
//
//	params := BinaryUpsertParams{
//		IDs: []string{"doc1", "doc2", "doc3"},
//		Vectors: [][]float32{
//			{0.1, 0.2, 0.3},
//			{0.4, 0.5, 0.6},
//			{0.7, 0.8, 0.9},
//		},
//		Metadata: []map[string]interface{}{
//			{"type": "document"},
//			{"type": "article"},
//			nil, // No metadata for doc3
//		},
//	}
//	err := collection.upsertBinary(ctx, params)
func (e *Collection) upsertBinary(ctx context.Context, params BinaryUpsertParams) error {
	if len(params.IDs) == 0 {
		return newValidationError(ErrEmptyIDs)
	}
	if len(params.Vectors) == 0 {
		return newValidationError(ErrEmptyVectors)
	}
	if len(params.IDs) != len(params.Vectors) {
		return newValidationError(fmt.Errorf("%w: got %d IDs and %d vectors", ErrIDsVectorsLengthMismatch, len(params.IDs), len(params.Vectors)))
	}
	if len(params.Metadata) > 0 && len(params.Metadata) != len(params.IDs) {
		return newValidationError(fmt.Errorf("%w: got %d metadata and %d IDs", ErrMetadataLengthMismatch, len(params.Metadata), len(params.IDs)))
	}
	documents := params.Documents
	if params.Contents != nil {
		if documents != nil {
			return newValidationError(fmt.Errorf("%w: Contents and Documents", ErrDocumentAndContents))
		}
		documents = params.Contents
	}
	if len(documents) > 0 && len(documents) != len(params.IDs) {
		return newValidationError(fmt.Errorf("%w: got %d documents and %d IDs", ErrDocumentsLengthMismatch, len(documents), len(params.IDs)))
	}
	for i, d := range documents {
		if !utf8.ValidString(d) {
			return newValidationError(fmt.Errorf("%w: item %d (id %q)", ErrDocumentNotUTF8, i, params.IDs[i]))
		}
	}

	// Encode vectors and read the shared dimension (validates equal lengths)
	vectorsB64, dimension, err := encodeVectorBatch(params.Vectors)
	if err != nil {
		return err
	}

	// Build the batch
	batch := internal.BinaryVectorBatch{
		Ids:        params.IDs,
		VectorsB64: vectorsB64,
		Dimension:  dimension,
	}

	// Add metadata if provided, coerced to epoch ms on per-entry copies.
	if len(params.Metadata) > 0 {
		metadata := make([]*map[string]interface{}, len(params.Metadata))
		for i := range params.Metadata {
			if params.Metadata[i] != nil {
				m := coerceMapDatetimes(params.Metadata[i])
				metadata[i] = &m
			}
		}
		batch.Metadata = metadata
	}

	// Add documents if provided. Copy into a per-iteration local before
	// taking its address.
	if len(documents) > 0 {
		// An empty entry stays nil, which goes out as null: no text for that vector.
		sent := make([]*string, len(documents))
		for i := range documents {
			if documents[i] != "" {
				d := documents[i]
				sent[i] = &d
			}
		}
		batch.Document = sent
	}

	req := internal.BinaryUpsertRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
		Batch:          batch,
	}

	_, httpResp, err := e.client.APIClient.VectorsAPI.UpsertVectorsBinary(ctx).
		BinaryUpsertRequest(req).
		Execute()
	return translateHTTPError(httpResp, err)
}

// QueryBinary performs similarity search using binary format for query vectors.
//
// This method is more efficient than Query for large batch queries as vectors
// are encoded in binary format, reducing payload size.
//
// Parameters:
//   - ctx: Context for cancellation and timeouts
//   - params: BinaryQueryParams containing query vectors and search options
//
// Returns:
//   - *QueryResponse: Search results with IDs, distances, and requested fields
//   - error: Any error encountered during the search
//
// Example:
//
//	params := BinaryQueryParams{
//		QueryVectors: [][]float32{{0.1, 0.2, 0.3}, {0.4, 0.5, 0.6}},
//		TopK: 10,
//	}
//	results, err := collection.queryBinary(ctx, params)
func (e *Collection) queryBinary(ctx context.Context, params BinaryQueryParams) (*QueryResponse, error) {
	if len(params.QueryVectors) == 0 {
		return nil, newValidationError(ErrEmptyQueryVectors)
	}

	// Encode vectors and read the shared dimension (validates equal lengths)
	vectorsB64, dimension, err := encodeVectorBatch(params.QueryVectors)
	if err != nil {
		return nil, err
	}

	// Build the batch
	batch := internal.BinaryQueryBatch{
		VectorsB64: vectorsB64,
		Dimension:  dimension,
	}

	req := internal.BinaryQueryRequest{
		CollectionName: &e.collectionName,
		EncryptionKey:  e.encryptionKeyField(),
		Batch:          batch,
		Filters:        coerceMapDatetimes(params.Filters),
		Include:        params.Include,
	}

	req.TopK, req.NProbes, req.Greedy = nullableQueryOpts(params.TopK, params.NProbes, params.Greedy)
	if params.RerankMult != nil {
		req.RerankMult = *internal.NewNullableInt32(params.RerankMult)
	}
	h := buildHybrid(params.Text, params.TextFields, params.TextFieldWeights, params.RequireAllTerms, params.Alpha, params.RrfK, params.WindowMult)
	req.Text, req.TextFields, req.TextFieldWeights = h.Text, h.TextFields, h.TextFieldWeights
	req.RequireAllTerms, req.Alpha, req.RrfK, req.WindowMult = h.RequireAllTerms, h.Alpha, h.RrfK, h.WindowMult

	result, httpResp, err := e.client.APIClient.VectorsAPI.QueryVectorsBinary(ctx).
		BinaryQueryRequest(req).
		Execute()
	return result, translateHTTPError(httpResp, err)
}
