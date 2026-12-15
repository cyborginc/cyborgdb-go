package cyborgdb

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"testing"
)

// The names that predate collections keep working: each one sends the same
// request as its replacement, and setting an old name together with its
// replacement is a validation error that sends nothing.

func TestCreateIndexSendsTheCollectionRequest(t *testing.T) {
	srv, rec := recordServer(t, 200, `{"status":"success","message":"ok"}`)
	client, err := NewClient(srv.URL, "test-key")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	key := make([]byte, KeySize)
	index, err := client.CreateIndex(context.Background(), &CreateIndexParams{
		IndexName: "idx", IndexKey: key, Dimension: Int32(4), Metric: String("cosine"),
	})
	if err != nil {
		t.Fatalf("CreateIndex: %v", err)
	}
	if rec.Path != "/v1/collections/create" {
		t.Errorf("path = %s, want /v1/collections/create", rec.Path)
	}
	wantKey, _ := keyBytesToHex(key)
	if rec.Body["collection_name"] != "idx" || rec.Body["encryption_key"] != *wantKey ||
		rec.Body["dimension"] != float64(4) || rec.Body["metric"] != "cosine" {
		t.Errorf("body = %v", rec.Body)
	}
	for _, old := range []string{"index_name", "index_key"} {
		if _, sent := rec.Body[old]; sent {
			t.Errorf("body carries %s: %v", old, rec.Body)
		}
	}
	if index.GetCollectionName() != "idx" || index.GetIndexName() != "idx" {
		t.Errorf("names = %q / %q, want idx", index.GetCollectionName(), index.GetIndexName())
	}
}

func TestCreateIndexValidatesLikeCreateCollection(t *testing.T) {
	client, err := NewClient("http://localhost:8000", "test-key")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := client.CreateIndex(context.Background(), nil); !errors.Is(err, ErrNilParams) {
		t.Errorf("CreateIndex(nil) = %v, want ErrNilParams", err)
	}
	if _, err := client.CreateIndex(context.Background(), &CreateIndexParams{IndexName: "idx"}); !errors.Is(err, ErrMissingKeyOrKMS) {
		t.Errorf("CreateIndex without a key = %v, want ErrMissingKeyOrKMS", err)
	}
}

func TestLoadIndexAndListIndexesUseCollectionRoutes(t *testing.T) {
	srv, rec := recordServer(t, 200, describeBody)
	client, err := NewClient(srv.URL, "test-key")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	index, err := client.LoadIndex(context.Background(), "idx", make([]byte, KeySize))
	if err != nil {
		t.Fatalf("LoadIndex: %v", err)
	}
	if rec.Path != "/v1/collections/describe" || rec.Body["collection_name"] != "idx" {
		t.Errorf("LoadIndex sent %s %v", rec.Path, rec.Body)
	}
	if index.GetCollectionName() != "idx" {
		t.Errorf("LoadIndex name = %q, want idx", index.GetCollectionName())
	}

	srv, rec = recordServer(t, 200, `{"collections":["a","b"]}`)
	client, _ = NewClient(srv.URL, "test-key")
	names, err := client.ListIndexes(context.Background())
	if err != nil || !reflect.DeepEqual(names, []string{"a", "b"}) {
		t.Errorf("ListIndexes = %v, %v; want [a b]", names, err)
	}
	if rec.Path != "/v1/collections/list" {
		t.Errorf("ListIndexes path = %s, want /v1/collections/list", rec.Path)
	}
}

func TestDeleteIndexDeletesTheCollection(t *testing.T) {
	for name, del := range map[string]func(*Collection) error{
		"DeleteCollection": func(c *Collection) error { return c.DeleteCollection(context.Background()) },
		"DeleteIndex":      func(c *Collection) error { return c.DeleteIndex(context.Background()) },
	} {
		t.Run(name, func(t *testing.T) {
			srv, rec := recordServer(t, 200, `{"status":"success","message":"ok"}`)
			collection, _ := keyedCollection(t, srv.URL)
			if err := del(collection); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if rec.Method != http.MethodPost || rec.Path != "/v1/collections/delete" || rec.Body["collection_name"] != "idx" {
				t.Errorf("request = %s %s %v", rec.Method, rec.Path, rec.Body)
			}
		})
	}
}

func TestDescribeFillsTheDeprecatedIndexName(t *testing.T) {
	srv, _ := recordServer(t, 200, describeBody)
	collection, _ := keyedCollection(t, srv.URL)
	got, err := collection.Describe(context.Background())
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	oldName := func(d *IndexDescription) string { return d.IndexName }
	if oldName(got) != got.CollectionName {
		t.Errorf("IndexName = %q, want %q", oldName(got), got.CollectionName)
	}
}

// sentItem upserts input against a recording server and returns the request
// body, or the error with no request sent.
func sentUpsert(t *testing.T, input UpsertInput) (map[string]interface{}, error) {
	t.Helper()
	srv, rec := recordServer(t, 200, `{"status":"success","message":"ok"}`)
	collection, _ := keyedCollection(t, srv.URL)
	err := collection.Upsert(context.Background(), input)
	if err != nil && rec.Path != "" {
		t.Errorf("a request was sent to %s despite %v", rec.Path, err)
	}
	return rec.Body, err
}

func TestVectorItemDocument(t *testing.T) {
	item := VectorItem{Id: "a", Vector: []float32{1, 0}}
	item.SetDocument("text")
	body, err := sentUpsert(t, VectorItems{item})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	sent := body["items"].([]any)[0].(map[string]any)
	if sent["document"] != "text" {
		t.Errorf("sent item = %v, want document text", sent)
	}
	if _, old := sent["contents"]; old {
		t.Errorf("sent item carries contents: %v", sent)
	}
	if !item.HasDocument() || item.GetDocument() != "text" {
		t.Errorf("GetDocument = %q", item.GetDocument())
	}
}

func TestVectorItemSameDocumentAndContentsIsAccepted(t *testing.T) {
	text := VectorItem{Id: "a", Vector: []float32{1, 0}, Document: String("é")}
	text.SetContentsString("é")
	raw := []byte("é")
	bytes := VectorItem{Id: "b", Vector: []float32{1, 0}, Document: String("é")}
	bytes.SetContents(Contents{Bytes: &raw})
	body, err := sentUpsert(t, VectorItems{text, bytes})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	for i, item := range body["items"].([]any) {
		sent := item.(map[string]any)
		if sent["document"] != "é" {
			t.Errorf("item %d: sent %v, want document é", i, sent)
		}
		if _, old := sent["contents"]; old {
			t.Errorf("item %d: sent contents: %v", i, sent)
		}
	}
}

func TestVectorItemDocumentAndContentsIsAnError(t *testing.T) {
	item := VectorItem{Id: "a", Vector: []float32{1, 0}, Document: String("new")}
	item.SetContentsString("old")
	_, err := sentUpsert(t, VectorItems{item})
	var verr *ValidationError
	if !errors.As(err, &verr) || !errors.Is(err, ErrDocumentAndContents) {
		t.Errorf("err = %v, want a ValidationError wrapping ErrDocumentAndContents", err)
	}
}

func TestVectorItemDocumentWithNullContentsIsAccepted(t *testing.T) {
	item := VectorItem{Id: "a", Vector: []float32{1, 0}, Document: String("text")}
	item.SetContentsNil()
	body, err := sentUpsert(t, VectorItems{item})
	if err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	sent := body["items"].([]any)[0].(map[string]any)
	if sent["document"] != "text" {
		t.Errorf("sent item = %v, want document text", sent)
	}
	if _, old := sent["contents"]; old {
		t.Errorf("sent item carries contents: %v", sent)
	}
}

func TestVectorItemDocumentMustBeUTF8(t *testing.T) {
	item := VectorItem{Id: "a", Vector: []float32{1, 0}, Document: String(string([]byte{0xff}))}
	_, err := sentUpsert(t, VectorItems{item})
	if !errors.Is(err, ErrDocumentNotUTF8) || !errors.Is(err, ErrContentsNotUTF8) {
		t.Errorf("err = %v, want ErrDocumentNotUTF8 (alias ErrContentsNotUTF8)", err)
	}
}

func TestBinaryUpsertDocuments(t *testing.T) {
	for name, params := range map[string]BinaryUpsertParams{
		"Documents": {IDs: []string{"a", "b"}, Vectors: [][]float32{{1, 0}, {0, 1}}, Documents: []string{"x", ""}},
		"Contents":  {IDs: []string{"a", "b"}, Vectors: [][]float32{{1, 0}, {0, 1}}, Contents: []string{"x", ""}},
	} {
		t.Run(name, func(t *testing.T) {
			body, err := sentUpsert(t, params)
			if err != nil {
				t.Fatalf("Upsert: %v", err)
			}
			batch := body["batch"].(map[string]any)
			if !reflect.DeepEqual(batch["document"], []any{"x", nil}) {
				t.Errorf("batch document = %v, want [x <nil>]", batch["document"])
			}
			if _, old := batch["contents"]; old {
				t.Errorf("batch carries contents: %v", batch)
			}
		})
	}

	both := BinaryUpsertParams{IDs: []string{"a"}, Vectors: [][]float32{{1, 0}}, Documents: []string{"x"}, Contents: []string{"x"}}
	if _, err := sentUpsert(t, both); !errors.Is(err, ErrDocumentAndContents) {
		t.Errorf("Documents and Contents: err = %v, want ErrDocumentAndContents", err)
	}
	short := BinaryUpsertParams{IDs: []string{"a", "b"}, Vectors: [][]float32{{1, 0}, {0, 1}}, Documents: []string{"x"}}
	if _, err := sentUpsert(t, short); !errors.Is(err, ErrDocumentsLengthMismatch) || !errors.Is(err, ErrContentsLengthMismatch) {
		t.Errorf("short Documents: err = %v, want ErrDocumentsLengthMismatch", err)
	}
}

func TestQueryDocument(t *testing.T) {
	for name, params := range map[string]QueryParams{
		"QueryDocument": {QueryDocument: String("hello")},
		"QueryContents": {QueryContents: String("hello")},
	} {
		t.Run(name, func(t *testing.T) {
			srv, rec := recordServer(t, 200, `{"results":[]}`)
			collection, _ := keyedCollection(t, srv.URL)
			if _, err := collection.Query(context.Background(), params); err != nil {
				t.Fatalf("Query: %v", err)
			}
			if rec.Body["query_document"] != "hello" {
				t.Errorf("body = %v, want query_document hello", rec.Body)
			}
			if _, old := rec.Body["query_contents"]; old {
				t.Errorf("body carries query_contents: %v", rec.Body)
			}
		})
	}

	srv, rec := recordServer(t, 200, `{"results":[]}`)
	collection, _ := keyedCollection(t, srv.URL)
	_, err := collection.Query(context.Background(), QueryParams{QueryDocument: String("a"), QueryContents: String("b")})
	var verr *ValidationError
	if !errors.As(err, &verr) || !errors.Is(err, ErrDocumentAndContents) {
		t.Errorf("err = %v, want a ValidationError wrapping ErrDocumentAndContents", err)
	}
	if rec.Path != "" {
		t.Errorf("a request was sent to %s", rec.Path)
	}
}

// Get sends every field when include is nil, only IDs when it is empty, and
// the deprecated "contents" as "document".
func TestGetInclude(t *testing.T) {
	for _, tc := range []struct {
		name    string
		include []string
		want    []any
	}{
		{"nil", nil, []any{"vector", "document", "metadata"}},
		{"empty", []string{}, []any{}},
		{"contents", []string{"contents", "metadata"}, []any{"document", "metadata"}},
		{"contents and document", []string{"document", "contents"}, []any{"document"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := recordServer(t, 200, `{"results":[]}`)
			collection, _ := keyedCollection(t, srv.URL)
			if _, err := collection.Get(context.Background(), []string{"a"}, tc.include); err != nil {
				t.Fatalf("Get: %v", err)
			}
			if rec.Path != "/v1/vectors/get" || !reflect.DeepEqual(rec.Body["include"], tc.want) {
				t.Errorf("%s include = %v, want %v", rec.Path, rec.Body["include"], tc.want)
			}
		})
	}
}
