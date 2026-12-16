// Package cyborgdb provides a Go client for CyborgDB, the confidential vector database.
//
// # Datetimes in metadata and filters
//
// CyborgDB stores datetimes as integer milliseconds since the Unix epoch (UTC).
// Any time.Time (or non-nil *time.Time) in upsert metadata or in filter
// operands is converted to that form before the request is sent, including
// values nested in maps, slices, arrays, and pointers to them. This is what
// makes range filters such as {"created": {"$gte": t}} work. The caller's maps
// are not modified.
//
// Two consequences to be aware of:
//   - The zero time.Time{} is converted like any other value, to
//     -62135596800000 (0001-01-01T00:00:00Z). It is not treated as "unset": it
//     sorts before every real date and matches $lt filters. Omit the field, or
//     store nil, to leave a datetime unset.
//   - Metadata read back (Get, Query, QueryMetadata) holds the stored number,
//     decoded as float64, not a time.Time. Use time.UnixMilli(int64(v)) to
//     convert it back.
//
// Struct fields and named types based on time.Time are not converted; they
// serialize through encoding/json as before.
//
// This file defines public types used throughout the client API.
package cyborgdb

import (
	"github.com/cyborginc/cyborgdb-go/internal"
)

// Re-export commonly used internal types for public API convenience.
// These maintain compatibility with the internal OpenAPI generated models.

// GetResponse represents the response from Get operations, containing retrieved vectors and metadata.
type GetResponse = internal.GetResponse

// VectorItems is a slice of VectorItem used for type-safe upsert operations.
type VectorItems []VectorItem

// UpsertInput is implemented by types that can be passed to Upsert.
// Valid types are VectorItems and BinaryUpsertParams.
type UpsertInput interface {
	isUpsertInput()
}

// QueryInput is implemented by types that can be passed to Query.
// Valid types are QueryParams and BinaryQueryParams.
type QueryInput interface {
	isQueryInput()
}

// isUpsertInput implements UpsertInput for VectorItems.
func (VectorItems) isUpsertInput() {}

// isUpsertInput implements UpsertInput for BinaryUpsertParams.
func (BinaryUpsertParams) isUpsertInput() {}

// isQueryInput implements QueryInput for QueryParams.
func (QueryParams) isQueryInput() {}

// isQueryInput implements QueryInput for BinaryQueryParams.
func (BinaryQueryParams) isQueryInput() {}

// QueryResponse represents the response from similarity search operations.
type QueryResponse = internal.QueryResponse

// QueryResultItem represents a single result from a similarity search query.
type QueryResultItem = internal.QueryResultItem

// ListIDsResponse represents the response from ListIDs operations.
type ListIDsResponse = internal.ListIDsResponse

// QueryMetadataResponse represents the response from QueryMetadata operations:
// the matching items (Results) and their IDs.
//
// Results holds one MetadataResult row per match. On a text (BM25) query each
// row carries a relevance Score, in descending order; on a filter-only query
// each row is just an Id (Score unset). Ids is retained for callers that only
// read IDs.
type QueryMetadataResponse = internal.QueryMetadataResponse

// MetadataResult is one row of a QueryMetadata result: the item Id, plus a BM25
// relevance Score (accessed via GetScore/HasScore) present only on the text
// path. A filter-only query has nothing to score, so Score is unset there —
// the same convention Query uses for distance vs. score. Mirrors the Python
// SDK's MetadataResult.
type MetadataResult = internal.MetadataResult

// BM25Config is the BM25 scorer config a collection reports back via
// Collection.BM25: K1 (term-frequency saturation) and B (length
// normalization) as supplied at create time or their defaults, plus
// AnalyzerVersion identifying the tokenizer/stemmer pipeline the corpus was
// indexed with. Present only for collections with at least one full-text field.
type BM25Config = internal.BM25Config

// QueryMetadataParams configures a metadata-only query.
//
// Filters resolve entirely from the encrypted metadata index — there is no
// post-filter stage — so the collection's MetadataSchema is enforced here rather
// than being the performance hint it is on Query: $regex/$contains require a
// pattern field, and a field created with Filterable=false cannot be filtered
// on at all. Both come back as an error; use Query with a vector instead.
type QueryMetadataParams struct {
	// Filters is a MongoDB-style filter; nil or empty matches everything.
	// time.Time operands are sent as epoch milliseconds; see the package
	// documentation on datetimes.
	Filters map[string]interface{}
	// TopK caps the IDs returned, applied AFTER OrderBy. Zero returns all.
	TopK int32
	// OrderBy sorts matches by a metadata field, post-filter. Empty leaves
	// the result unordered.
	OrderBy string
	// Ascending sets the sort direction when OrderBy is set. Nil uses the
	// service default (ascending); pass cyborgdb.Bool(false) for descending.
	// It is ignored when OrderBy is empty.
	Ascending *bool

	// Text adds a BM25 full-text leg, ranking matches by relevance (requires an
	// index with at least one full-text field). Results then carry a Score in
	// descending order, and any Filters act as a pre-filter. OrderBy is not
	// supported alongside Text. Nil/empty keeps this a filter-only query.
	Text *string

	// TextFields restricts the text leg to these full-text fields; nil means
	// all of them. Naming a non-full-text field is rejected by the service.
	TextFields []string

	// TextFieldWeights are per-field weights on the summed per-field BM25
	// scores, parallel to the searched fields. Nil means 1.0 each.
	TextFieldWeights []float32

	// RequireAllTerms requires every query term to match (AND) instead of any
	// (OR, the default). Nil uses the server default.
	RequireAllTerms *bool
}

// Storage precision constants for the on-disk rerank-vector dtype.
//
// The float tiers store rerank vectors as IEEE floats. The TurboQuant ("tq")
// tiers quantize each dimension to the given number of bits, trading a small
// recall/latency cost for large storage savings. The precision is chosen when
// the collection is created and is immutable.
const (
	// StoragePrecisionFloat32 stores rerank vectors as 32-bit floats (default).
	StoragePrecisionFloat32 = "float32"
	// StoragePrecisionFloat16 stores rerank vectors as 16-bit floats, halving disk usage.
	StoragePrecisionFloat16 = "float16"
	// StoragePrecisionTQ12 uses TurboQuant with 12 bits per dimension.
	StoragePrecisionTQ12 = "tq12"
	// StoragePrecisionTQ8 uses TurboQuant with 8 bits per dimension.
	StoragePrecisionTQ8 = "tq8"
	// StoragePrecisionTQ6 uses TurboQuant with 6 bits per dimension.
	StoragePrecisionTQ6 = "tq6"
	// StoragePrecisionTQ4 uses TurboQuant with 4 bits per dimension (~8x smaller, ~94% recall@100).
	StoragePrecisionTQ4 = "tq4"
)

// CreateCollectionParams defines the parameters for creating a new encrypted
// collection (a DiskIVF index).
//
// At least one of EncryptionKey or KmsName must be provided:
//
//   - EncryptionKey only — the SDK supplies the 32-byte key directly.
//   - KmsName only — the service generates a fresh key and wraps it under the
//     named kms.registry entry; the SDK never sees the plaintext key.
//
// Supplying both is rejected by the service with a 400: the named slot already
// determines the key source.
type CreateCollectionParams struct {
	// CollectionName is the unique identifier for this collection. It may
	// contain only letters, digits, '.', '_' and '-'.
	CollectionName string `json:"collection_name"`

	// EncryptionKey is the 32-byte encryption key. Optional when KmsName is
	// set (the service generates and wraps the key); required otherwise.
	EncryptionKey []byte `json:"encryption_key,omitempty"`

	// KmsName is the name of a kms.registry entry in the service config.
	// When supplied, the service handles key generation and wrapping.
	KmsName *string `json:"kms_name,omitempty"`

	// Dimension is the vector dimensionality for this collection.
	// If nil, the server auto-detects dimensionality from the first upsert.
	Dimension *int32 `json:"dimension,omitempty"`

	// Metric specifies the distance metric for similarity calculations:
	// "euclidean", "squared_euclidean" or "cosine". Defaults to "euclidean"
	// if not specified.
	Metric *string `json:"metric,omitempty"`

	// EmbeddingModel optionally names an embedding model; the service then
	// embeds an item's Document when it is upserted without a vector.
	EmbeddingModel *string `json:"embedding_model,omitempty"`

	// StoragePrecision selects the on-disk rerank-vector dtype, chosen at
	// create time and immutable. Use StoragePrecisionFloat32 (default),
	// StoragePrecisionFloat16, or a TurboQuant tier (StoragePrecisionTQ12,
	// StoragePrecisionTQ8, StoragePrecisionTQ6, StoragePrecisionTQ4), with TQ4
	// the most aggressive. All tiers work with every metric.
	StoragePrecision *string `json:"storage_precision,omitempty"`

	// MetadataSchema is the per-field metadata indexing policy, fixed at
	// create time and immutable. Fields left out are filterable (opt-out
	// posture); Pattern requires Filterable. On Query this only decides how a
	// filter resolves — index vs. post-filter, same rows either way — but
	// QueryMetadata enforces it.
	//
	//	MetadataSchema: map[string]cyborgdb.MetadataFieldPolicy{
	//		"title": {Filterable: ptr(true), Pattern: ptr(true)},
	//	}
	//
	// A field can also opt into BM25 full-text search with FullText=true (which
	// implies Filterable=false and is incompatible with Pattern=true); the
	// TextFields shorthand below marks fields FullText for you.
	MetadataSchema map[string]MetadataFieldPolicy `json:"metadata_schema,omitempty"`

	// TextFields marks these metadata fields FullText=true — routing their
	// string values through the BM25 analyzer so they are searchable by
	// Collection.QueryMetadata (Text) and hybrid Query (Text). Shorthand for
	// the FullText policy in MetadataSchema. BM25 is opt-in: a collection with
	// no full-text field writes no BM25 config at all.
	TextFields []string `json:"text_fields,omitempty"`

	// Bm25K1 tunes term-frequency saturation for the BM25 scorer (default 1.2).
	// Requires at least one full-text field. Nil uses the default.
	Bm25K1 *float64 `json:"bm25_k1,omitempty"`

	// Bm25B tunes length-normalization strength for the BM25 scorer (default
	// 0.75). Requires at least one full-text field. Nil uses the default.
	Bm25B *float64 `json:"bm25_b,omitempty"`
}

// CreateIndexParams is the parameter struct of the deprecated CreateIndex. Its
// IndexName and IndexKey are CreateCollectionParams' CollectionName and
// EncryptionKey; every other field means the same.
//
// Deprecated: Use CreateCollectionParams with Client.CreateCollection.
type CreateIndexParams struct {
	// IndexName is the collection's name.
	IndexName string `json:"index_name"`

	// IndexKey is the 32-byte encryption key.
	IndexKey []byte `json:"index_key,omitempty"`

	KmsName          *string                        `json:"kms_name,omitempty"`
	Dimension        *int32                         `json:"dimension,omitempty"`
	Metric           *string                        `json:"metric,omitempty"`
	EmbeddingModel   *string                        `json:"embedding_model,omitempty"`
	StoragePrecision *string                        `json:"storage_precision,omitempty"`
	MetadataSchema   map[string]MetadataFieldPolicy `json:"metadata_schema,omitempty"`
	TextFields       []string                       `json:"text_fields,omitempty"`
	Bm25K1           *float64                       `json:"bm25_k1,omitempty"`
	Bm25B            *float64                       `json:"bm25_b,omitempty"`
}

// collectionParams is p under the current names.
func (p *CreateIndexParams) collectionParams() *CreateCollectionParams {
	return &CreateCollectionParams{
		CollectionName:   p.IndexName,
		EncryptionKey:    p.IndexKey,
		KmsName:          p.KmsName,
		Dimension:        p.Dimension,
		Metric:           p.Metric,
		EmbeddingModel:   p.EmbeddingModel,
		StoragePrecision: p.StoragePrecision,
		MetadataSchema:   p.MetadataSchema,
		TextFields:       p.TextFields,
		Bm25K1:           p.Bm25K1,
		Bm25B:            p.Bm25B,
	}
}

// MetadataFieldPolicy is one field's entry in a CreateCollectionParams.MetadataSchema:
// Filterable builds inverted-index postings, Pattern additionally builds the
// regex dictionary that $regex / $contains need. Both default to the shipped
// posture when nil (filterable, not pattern).
type MetadataFieldPolicy = internal.MetadataFieldPolicy

// TrainParams defines the parameters for training an encrypted collection.
//
// Training optimizes the collection for better performance by clustering vectors
// and building internal data structures. All parameters are optional and have
// sensible defaults.
//
// Parameters:
//   - BatchSize: Number of vectors processed per training batch (default: 2048)
//   - MaxIters: Maximum training iterations (default: 100)
//   - Tolerance: Convergence tolerance for training (default: 1e-6)
//   - MaxMemory: Maximum memory usage in MB, 0 = no limit (default: 0)
//   - NLists: Number of IVF clusters, 0 = auto-determine (default: 0)
type TrainParams struct {
	// BatchSize controls how many vectors are processed in each training batch.
	// Larger batches may train faster but use more memory. Default: 2048.
	BatchSize *int32 `json:"batch_size,omitempty"`

	// MaxIters sets the maximum number of training iterations.
	// Training may stop early if convergence is reached. Default: 100.
	MaxIters *int32 `json:"max_iters,omitempty"`

	// Tolerance defines the convergence threshold for training.
	// Lower values mean more precise training but longer time. Default: 1e-6.
	Tolerance *float64 `json:"tolerance,omitempty"`

	// MaxMemory limits memory usage during training in MB.
	// Set to 0 for no limit. Default: 0 (unlimited).
	MaxMemory *int32 `json:"max_memory,omitempty"`

	// NLists specifies the number of IVF clusters for index partitioning.
	// Set to 0 for automatic determination based on data size. Default: 0 (auto).
	NLists *int32 `json:"n_lists,omitempty"`
}

// BinaryUpsertParams defines the parameters for binary format vector upserts.
//
// This is more efficient than regular Upsert for large batches as vectors are
// sent as base64-encoded binary data instead of JSON arrays.
//
// Parameters:
//   - IDs: Slice of unique identifiers for each vector (required)
//   - Vectors: 2D slice of float32 vectors, shape [n_vectors][dimension] (required)
//   - Metadata: Optional metadata for each vector (must match IDs length if provided)
//   - Documents: Optional text for each vector (must match IDs length if provided)
type BinaryUpsertParams struct {
	// IDs contains unique identifiers for each vector.
	// Length must match the number of vectors.
	IDs []string

	// Vectors contains the vector data as a 2D slice.
	// Shape should be [n_vectors][dimension].
	Vectors [][]float32

	// Metadata contains optional metadata for each vector.
	// If provided, length must match IDs length.
	// Use nil for vectors without metadata.
	// time.Time values are sent as epoch milliseconds; see the package
	// documentation on datetimes.
	Metadata []map[string]interface{}

	// Documents contains optional text for each vector.
	// If provided, length must match IDs length.
	// An empty string sends no text for that vector.
	Documents []string

	// Contents is the deprecated name for Documents. Setting both is an error.
	//
	// Deprecated: Use Documents.
	Contents []string
}

// BinaryQueryParams defines the parameters for binary format similarity search.
//
// This is more efficient than regular Query for batch queries as vectors are
// sent as base64-encoded binary data instead of JSON arrays.
//
// Parameters:
//   - QueryVectors: 2D slice of query vectors, shape [n_queries][dimension] (required)
//   - TopK: Number of nearest neighbors to return (optional, defaults to 100)
//   - NProbes: Number of IVF lists to probe (optional)
//   - Greedy: Enable greedy search mode (optional)
//   - Filters: Metadata filters to apply (optional)
//   - Include: Fields to include in response: "distance", "metadata" (optional)
type BinaryQueryParams struct {
	// QueryVectors contains the query vectors as a 2D slice.
	// Shape should be [n_queries][dimension].
	QueryVectors [][]float32

	// TopK specifies the number of nearest neighbors to return.
	// Defaults to 100 if not specified.
	TopK int32

	// NProbes controls the search accuracy vs speed trade-off for IVF indexes.
	// Higher values = more accurate but slower.
	NProbes *int32

	// Greedy enables greedy search mode for potentially faster results.
	Greedy *bool

	// RerankMult is the stage-1 retrieval multiplier for reranking indexes.
	// Higher values retrieve more candidates before reranking, trading speed
	// for recall. If not set, the server applies its default (10).
	RerankMult *int32

	// Filters applies metadata-based filtering to search results.
	// time.Time operands are sent as epoch milliseconds; see the package
	// documentation on datetimes.
	Filters map[string]interface{}

	// Include specifies which fields to return in results.
	// Allowed values: "distance", "metadata". Any other value is rejected by
	// the server with a 422. Nil or empty returns only IDs.
	Include []string

	// Text turns this into a hybrid (BM25 + vector) query against a collection with
	// at least one full-text field. Hybrid results carry a fused Score instead
	// of a distance. Nil/empty leaves the query text-free (pure vector search).
	// See QueryParams for the text-leg / fusion knobs below.
	Text *string

	// TextFields restricts the text leg to these full-text fields; nil means all.
	TextFields []string

	// TextFieldWeights are per-field weights, parallel to the searched fields.
	TextFieldWeights []float32

	// RequireAllTerms requires every query term to match (AND vs OR).
	RequireAllTerms *bool

	// Alpha blends the two legs in [0, 1] (0 = BM25, 1 = vector; default 0.5).
	Alpha *float64

	// RrfK is the RRF rank-smoothing constant (> 0; default 60).
	RrfK *float64

	// WindowMult sets per-leg candidate depth as a multiple of TopK (>= 1; default 3).
	WindowMult *int32
}

// QueryParams defines the parameters for similarity search queries.
//
// Supports both single vector queries and batch queries. Exactly one of
// QueryVector, BatchQueryVectors, or QueryDocument must be provided.
//
// Query Types:
//   - Vector query: Provide QueryVector for single query or BatchQueryVectors for batch
//   - Text query: Provide QueryDocument, which the service embeds with the
//     collection's embedding model
//
// Required fields: TopK.
// Optional fields: NProbes, Greedy, Filters, Include (and one query input).
type QueryParams struct {
	// QueryVector contains the query vector for single vector similarity search.
	// Mutually exclusive with BatchQueryVectors and QueryDocument.
	QueryVector []float32 `json:"query_vector,omitempty"`

	// BatchQueryVectors contains multiple query vectors for batch similarity search.
	// Results will be returned for each query vector in the same order.
	// Mutually exclusive with QueryVector and QueryDocument.
	BatchQueryVectors [][]float32 `json:"query_vectors,omitempty"`

	// QueryDocument is text to search by: the service embeds it with the
	// collection's embedding model and searches with the result.
	// Mutually exclusive with QueryVector and BatchQueryVectors.
	QueryDocument *string `json:"query_document,omitempty"`

	// QueryContents is the deprecated name for QueryDocument. Setting both is
	// an error.
	//
	// Deprecated: Use QueryDocument.
	QueryContents *string `json:"query_contents,omitempty"`

	// TopK specifies the number of nearest neighbors to return (required).
	// Must be > 0. Server may have maximum limits.
	TopK int32 `json:"top_k"`

	// NProbes controls the search accuracy vs speed trade-off for IVF indexes.
	// Higher values = more accurate but slower. If not set, uses the collection default.
	NProbes *int32 `json:"n_probes,omitempty"`

	// Greedy enables greedy search mode for potentially faster results.
	// May affect result quality. If not set, uses the collection default.
	Greedy *bool `json:"greedy,omitempty"`

	// RerankMult is the stage-1 retrieval multiplier for reranking indexes.
	// Higher values retrieve more candidates before reranking, trading speed
	// for recall. If not set, the server applies its default (10).
	RerankMult *int32 `json:"rerank_mult,omitempty"`

	// Filters applies metadata-based filtering to search results.
	// Map keys are metadata field names, values are filter criteria.
	// Exact filter syntax depends on server implementation.
	// time.Time operands are sent as epoch milliseconds; see the package
	// documentation on datetimes.
	Filters map[string]interface{} `json:"filters,omitempty"`

	// Include specifies which fields to return in results.
	// Allowed values: "distance", "metadata". Any other value is rejected by
	// the server with a 422. Nil or empty returns only IDs.
	Include []string `json:"include"`

	// Text turns this into a hybrid (BM25 + vector) query against a collection with
	// at least one full-text field; a query vector is still required. Hybrid
	// results carry a fused Score (larger = more relevant, descending) instead
	// of a distance. Nil/empty leaves the query text-free (pure vector search).
	Text *string `json:"text,omitempty"`

	// TextFields restricts the text leg to these full-text fields; nil means
	// all of them. Naming a non-full-text field is rejected by the service.
	TextFields []string `json:"text_fields,omitempty"`

	// TextFieldWeights are per-field weights on the summed per-field BM25
	// scores, parallel to the searched fields. Nil means 1.0 each.
	TextFieldWeights []float32 `json:"text_field_weights,omitempty"`

	// RequireAllTerms requires every query term to match (AND) instead of any
	// (OR, the default). Nil uses the server default.
	RequireAllTerms *bool `json:"require_all_terms,omitempty"`

	// Alpha blends the two legs in [0, 1]: 0 = pure BM25, 1 = pure vector.
	// Nil uses the server default (0.5).
	Alpha *float64 `json:"alpha,omitempty"`

	// RrfK is the RRF rank-smoothing constant (> 0). Nil uses the server
	// default (60).
	RrfK *float64 `json:"rrf_k,omitempty"`

	// WindowMult sets per-leg candidate depth as a multiple of TopK (>= 1).
	// Nil uses the server default (3).
	WindowMult *int32 `json:"window_mult,omitempty"`
}

// CreatedUser holds the credentials minted by Collection.CreateUser.
//
// The APIKey is returned exactly once and is never stored by the service —
// capture it immediately, as it cannot be recovered. Hand it to the user;
// they authenticate by passing it as the apiKey to NewClient and need no
// encryption key of their own.
type CreatedUser struct {
	// UserID is the hex-encoded identifier for the new user.
	UserID string `json:"user_id"`

	// APIKey is the cdbk_ user API key. Returned once; never recoverable.
	APIKey string `json:"api_key"`
}

// UserInfo describes a user provisioned for a collection, as returned by
// Collection.ListUsers.
type UserInfo struct {
	// UserID is the hex-encoded identifier for the user.
	UserID string `json:"user_id"`

	// Permissions is the granted subset of {"read", "write"}, derived from
	// which wrapped keys exist for the user (the cryptographic source of
	// truth), not a stored field.
	Permissions []string `json:"permissions"`
}

// CollectionDescription is a collection's configuration and state, as
// returned by Collection.Describe.
type CollectionDescription struct {
	// CollectionName is the collection's unique name.
	CollectionName string `json:"collection_name"`

	// IndexName holds the same value as CollectionName.
	//
	// Deprecated: Use CollectionName.
	IndexName string `json:"index_name"`

	// IndexType is the index type, for example "disk_ivf".
	IndexType string `json:"index_type"`

	// Dimension is the vector dimensionality; 0 before the first upsert when
	// the collection was created without an explicit dimension.
	Dimension int32 `json:"dimension"`

	// Metric is the distance metric ("euclidean", "cosine", or
	// "squared_euclidean").
	Metric string `json:"metric"`

	// StoragePrecision is the on-disk rerank-vector format the collection was
	// created with (StoragePrecisionFloat32 when none was set).
	StoragePrecision string `json:"storage_precision"`

	// NLists is the number of inverted lists: 1 for an untrained collection,
	// the trained cluster count after Train.
	NLists int32 `json:"n_lists"`

	// TrainingState is "untrained", "training", or "trained". A collection
	// waiting in the service's training queue still reports its current state.
	TrainingState string `json:"training_state"`

	// MetadataSchema is the per-field metadata indexing policy recorded at
	// create time; empty, never nil, under the default index-everything posture.
	MetadataSchema map[string]MetadataFieldPolicy `json:"metadata_schema"`

	// BM25 is the BM25 scorer config, or nil when the collection has no
	// full-text field.
	BM25 *BM25Config `json:"bm25"`

	// EmbeddingModel is the embedding model the collection was created with,
	// or nil when it has none.
	EmbeddingModel *string `json:"embedding_model,omitempty"`
}

// IndexDescription is the former name of CollectionDescription.
//
// Deprecated: Use CollectionDescription.
type IndexDescription = CollectionDescription

// TrainingStatus reports the service's training queue, as returned by
// Client.GetTrainingStatus.
type TrainingStatus struct {
	// TrainingCollections names the collections being trained or queued.
	TrainingCollections []string `json:"training_collections"`

	// QueuedCollections names the collections queued for training.
	QueuedCollections []string `json:"queued_collections"`

	// CurrentlyTraining names the collection training now, or is "" when
	// none is.
	CurrentlyTraining string `json:"currently_training"`

	// WorkerRunning reports whether the service's training worker is running.
	WorkerRunning bool `json:"worker_running"`

	// TrainingIndexes holds the same names as TrainingCollections.
	//
	// Deprecated: Use TrainingCollections.
	TrainingIndexes []string `json:"training_indexes"`
}

// EmbeddingModel describes an embedding model the service can use for
// auto-embedding, as returned by Client.ListEmbeddingModels.
type EmbeddingModel struct {
	// Name is the model name to pass as CreateCollectionParams.EmbeddingModel.
	Name string `json:"name"`

	// Revision is the pinned upstream revision of the model's weights.
	Revision string `json:"revision"`

	// Dimension is the dimensionality of the vectors the model produces.
	Dimension int32 `json:"dimension"`

	// MaxSeqLength is the longest input, in tokens, the model accepts.
	MaxSeqLength int32 `json:"max_seq_length"`

	// Normalize reports whether the model's vectors are unit length, so
	// cosine and inner product rank alike.
	Normalize bool `json:"normalize"`
}
