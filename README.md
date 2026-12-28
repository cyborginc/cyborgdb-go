<p align="center">
  <a href="https://www.cyborg.co">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/cyborginc/cyborgdb-go/main/assets/cyborgdb-logo-dark.svg">
      <img src="https://raw.githubusercontent.com/cyborginc/cyborgdb-go/main/assets/cyborgdb-logo-light.svg" alt="CyborgDB" width="320">
    </picture>
  </a>
</p>

# CyborgDB Go SDK

[![Go Reference](https://pkg.go.dev/badge/github.com/cyborginc/cyborgdb-go.svg)](https://pkg.go.dev/github.com/cyborginc/cyborgdb-go)
![License](https://img.shields.io/github/license/cyborginc/cyborgdb-go)
![Go Version](https://img.shields.io/github/go-mod/go-version/cyborginc/cyborgdb-go)

The **CyborgDB Go SDK** is the Go client for [CyborgDB](https://www.cyborg.co), an encrypted vector database from Cyborg Inc. CyborgDB performs vector search on encrypted data (encryption-in-use) and is self-hosted in your environment: Cyborg Inc. never receives your keys, vectors, or queries. The backing store holds only ciphertext; queries execute over ciphertext and only decrypt the candidates they score, transiently, in the service. Built with Go's type system and `context` support for services and microservices.

This SDK talks to `cyborgdb-service`, which you self-host alongside your app. The [Quickstart](https://docs.cyborg.co/quickstart) starts the service and reaches a first query in a few minutes.

## Key Features

- **Encryption-in-use**: Search runs over ciphertext; only the candidates being scored are decrypted, transiently, in the service
- **Encrypted ANN**: Disk-backed encrypted DiskIVF index ([benchmarks](https://www.cyborg.co/performance))
- **Filters on encrypted metadata**: Combine vector similarity with equality and range predicates in a single request
- **BYOK / HYOK**: Wrap per-collection keys with AWS KMS or AWS Secrets Manager, or hold the key client-side — you control the key material
- **Per-tenant key isolation**: Per-collection, per-user keys with cryptographic RBAC; revoke a user and their keys are erased
- **Idiomatic Go API**: Strong typing with `context` support for cancellation and timeouts

## Getting Started

To get started in minutes, check out our [Quickstart Guide](https://docs.cyborg.co/quickstart).


### Installation

1. Install [cyborgdb-service](https://hub.docker.com/r/cyborginc/cyborgdb-service) — the [Docker quickstart](https://docs.cyborg.co/versions/latest/service/guides/intro/quickstart-docker) walks through it:

```bash
# Pull the CyborgDB Service image
docker pull cyborginc/cyborgdb-service
```

2. Install `cyborgdb` SDK:

```bash
go get github.com/cyborginc/cyborgdb-go
```

### Usage

```go
package main

import (
    "context"
    "fmt"
    "log"
    
    cyborgdb "github.com/cyborginc/cyborgdb-go"
)

func main() {
    // Initialize the client
    client, err := cyborgdb.NewClient("http://localhost:8000", "your-api-key", false)
    if err != nil {
        log.Fatal(err)
    }
    
    // Generate a 32-byte encryption key
    encryptionKey, err := cyborgdb.GenerateKey()
    if err != nil {
        log.Fatal(err)
    }
    
    // Create an encrypted collection
    dimension := int32(128)
    createParams := &cyborgdb.CreateCollectionParams{
        CollectionName: "my-collection",
        EncryptionKey:  encryptionKey,
        Dimension:      &dimension,
    }
    
    collection, err := client.CreateCollection(context.Background(), createParams)
    if err != nil {
        log.Fatal(err)
    }
    
    // Add encrypted vector items
    items := cyborgdb.VectorItems{
        {
            Id:     "doc1",
            Vector: []float32{0.1, 0.2, 0.3}, // ... 128 dimensions
            Metadata: map[string]interface{}{
                "category": "greeting",
                "language": "en",
            },
        },
        {
            Id:     "doc2",
            Vector: []float32{0.4, 0.5, 0.6}, // ... 128 dimensions
            Metadata: map[string]interface{}{
                "category": "greeting",
                "language": "fr",
            },
        },
    }
    
    err = collection.Upsert(context.Background(), items)
    if err != nil {
        log.Fatal(err)
    }
    
    // Query the encrypted collection
    queryVector := []float32{0.1, 0.2, 0.3} // ... 128 dimensions
    queryParams := cyborgdb.QueryParams{
        QueryVector: queryVector,
        TopK:        10,
        Include:     []string{"distance", "metadata"},
    }
    response, err := collection.Query(context.Background(), queryParams)
    if err != nil {
        log.Fatal(err)
    }
    
    // Print the results. For a single-vector query the matches are in
    // Results.ArrayOfQueryResultItem (batch queries populate
    // ArrayOfArrayOfQueryResultItem instead).
    if response.Results.ArrayOfQueryResultItem != nil {
        for _, result := range *response.Results.ArrayOfQueryResultItem {
            fmt.Printf("ID: %s, Distance: %f\n", result.Id, result.GetDistance())
        }
    }
}
```

### Advanced Usage

#### Batch Queries

```go
// Search with multiple query vectors simultaneously
queryVectors := [][]float32{
    {0.1, 0.2, 0.3}, // ... first vector
    {0.4, 0.5, 0.6}, // ... second vector
}

queryParams := cyborgdb.QueryParams{
    BatchQueryVectors: queryVectors,
    TopK:              5,
    Include:           []string{"metadata"},
}
batchResults, err := collection.Query(context.Background(), queryParams)
if err != nil {
    log.Fatal(err)
}
```

#### Complex Metadata Filtering

```go
// Advanced metadata filtering with operators
complexFilter := map[string]interface{}{
    "$and": []map[string]interface{}{
        {"category": "greeting"},
        {"score": map[string]interface{}{"$gt": 0.8}},
        {"language": map[string]interface{}{"$in": []string{"en", "fr"}}},
    },
}

queryVector := []float32{0.1, 0.2, 0.3} // ... your query vector
nProbes := int32(1)
greedy := false

queryParams := cyborgdb.QueryParams{
    QueryVector: queryVector,
    TopK:        10,
    NProbes:     &nProbes,
    Greedy:      &greedy,
    Filters:     complexFilter,
    Include:     []string{"distance", "metadata"},
}
results, err := collection.Query(context.Background(), queryParams)
```

#### Inspecting Collections and the Service

```go
ctx := context.Background()

// A collection's configuration and state in one call
described, err := collection.Describe(ctx)
if err != nil {
    log.Fatal(err)
}
fmt.Println(described.CollectionName, described.Dimension, described.Metric, described.TrainingState)
if described.EmbeddingModel != nil { // nil when the collection has no embedding model
    fmt.Println("embedding model:", *described.EmbeddingModel)
}

// How many vectors the collection holds
count, err := collection.GetNumVectors(ctx)
if err != nil {
    log.Fatal(err)
}
fmt.Println("vectors:", count)

// Which collections the service is training or has queued
status, err := client.GetTrainingStatus(ctx)
if err != nil {
    log.Fatal(err)
}
fmt.Println(status.TrainingCollections, status.QueuedCollections, status.WorkerRunning)

// Embedding models available for auto-embedding
models, err := client.ListEmbeddingModels(ctx)
if err != nil {
    log.Fatal(err)
}
for _, m := range models {
    fmt.Println(m.Name, m.Dimension, m.MaxSeqLength)
}
```

#### Bring Your Own Key (BYOK) via KMS

When the service is configured with a `kms.registry` entry, the SDK can
delegate key management entirely to the server-side KMS. The service
generates the data encryption key, wraps it under the named KMS slot, and
persists the envelope — the SDK never sees or holds the key.

```go
// Create a KMS-backed collection — no EncryptionKey from the SDK side.
// "vendor-kms-slot" must match an entry in the service's cyborgdb.yaml.
kmsName := "vendor-kms-slot"
dimension := int32(128)
metric := "euclidean"
collection, err := client.CreateCollection(ctx, &cyborgdb.CreateCollectionParams{
    CollectionName: "kms-backed-collection",
    KmsName:        &kmsName,
    Dimension:      &dimension,
    Metric:         &metric,
})

// Reopening the collection later doesn't require a key either; the service
// resolves the data key from the collection's stored KMS envelope.
loaded, err := client.LoadCollection(ctx, "kms-backed-collection", nil)
```

Supply exactly one of `EncryptionKey` and `KmsName`: the service rejects a
request carrying both with a 400. To hold the key yourself, pass
`EncryptionKey` and leave `KmsName` unset.

> **How slots are configured.** A `kms.registry` slot is added to the
> service's `cyborgdb.yaml` by your **cyborgdb-service operator** — not
> from the SDK. Each slot declares one provider (`aws-kms` or
> `aws`) plus the AWS identifiers needed to wrap/unwrap data keys.
> For real-KMS slots (`aws-kms` / `aws`), set-up also requires IAM
> work on the customer's AWS account; see the
> [KMS and BYOK guide](https://docs.cyborg.co/versions/latest/service/guides/advanced/kms-byok) for the full operator + customer walkthrough.
> From the SDK side, you only need the slot name your operator
> provisioned.

### Names renamed in v0.19

v0.19 renames indexes to collections, the index key to the encryption key, and
an item's contents to its document. The old names still compile and behave as
before, marked `// Deprecated:` so linters such as staticcheck flag them; they
will be removed in a future release. Setting an old field together with its
new one is a `*ValidationError` wrapping `ErrDocumentAndContents`, except that
a `VectorItem` whose `Contents` and `Document` hold the same text is accepted,
as in the Python and JavaScript SDKs.

| Old name | New name |
| --- | --- |
| `CreateIndex`, `LoadIndex`, `ListIndexes` | `CreateCollection`, `LoadCollection`, `ListCollections` |
| `CreateIndexParams{IndexName, IndexKey}` | `CreateCollectionParams{CollectionName, EncryptionKey}` |
| `EncryptedIndex` | `Collection` |
| `DeleteIndex()`, `GetIndexName()` | `DeleteCollection()`, `GetCollectionName()` |
| `IndexDescription.IndexName` | `CollectionDescription.CollectionName` |
| `TrainingStatus.TrainingIndexes` | `TrainingStatus.TrainingCollections` |
| `VectorItem.Contents`, `SetContentsString` | `VectorItem.Document`, `SetDocument` |
| `BinaryUpsertParams.Contents` | `BinaryUpsertParams.Documents` |
| `QueryParams.QueryContents` | `QueryParams.QueryDocument` |
| `Get` include `"contents"` | `"document"` |
| `ErrContentsNotUTF8`, `ErrContentsLengthMismatch` | `ErrDocumentNotUTF8`, `ErrDocumentsLengthMismatch` |

`Describe` fills `IndexName` next to `CollectionName`, and `GetTrainingStatus`
fills `TrainingIndexes` next to `TrainingCollections`. Some changes have no
alias:

- `GetResponse` items carry `Document`; their `Contents` field is gone.
- `ListIDsResponse` and `QueryMetadataResponse` no longer have `Count`; use
  `len(resp.Ids)`.
- `TrainingStatus.RetrainThreshold` is gone; `TrainingStatus` now also reports
  `QueuedCollections`, `CurrentlyTraining` and `WorkerRunning`.

## Documentation

For more information on CyborgDB, see the [Cyborg Docs](https://docs.cyborg.co).

## License

The CyborgDB Go SDK is licensed under the MIT License.
