package cyborgdb

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// Code written against earlier releases sets an item's text through Contents.
// These pin that every old call shape still compiles and reaches the wire as
// the document, a UTF-8 string or null.

// sentContents upserts item against a recording server and returns the item's
// "document" as sent, and whether the key was present at all. It fails if the
// old "contents" key was sent.
func sentContents(t *testing.T, item VectorItem) (any, bool) {
	t.Helper()
	srv, rec := recordServer(t, 200, `{"status":"success","message":"ok"}`)
	index, _ := keyedCollection(t, srv.URL)
	if err := index.Upsert(context.Background(), VectorItems{item}); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	items, _ := rec.Body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("sent items = %v, want one", rec.Body["items"])
	}
	sent := items[0].(map[string]any)
	if old, ok := sent["contents"]; ok {
		t.Fatalf("item sent contents %v; want only document", old)
	}
	got, present := sent["document"]
	return got, present
}

func TestContentsOldCallShapesReachTheWire(t *testing.T) {
	text := "plain text"
	valid := []byte("café")
	cases := []struct {
		name    string
		set     func(*VectorItem)
		want    any
		present bool
	}{
		{"Contents.String", func(i *VectorItem) { i.SetContents(Contents{String: &text}) }, "plain text", true},
		{"Contents.Bytes valid UTF-8", func(i *VectorItem) { i.SetContents(Contents{Bytes: &valid}) }, "café", true},
		{"SetContentsString", func(i *VectorItem) { i.SetContentsString("s") }, "s", true},
		{"Contents with neither set", func(i *VectorItem) { i.SetContents(Contents{}) }, nil, true},
		{"SetContentsNil", func(i *VectorItem) { i.SetContentsNil() }, nil, true},
		{"field set to nil", func(i *VectorItem) { i.Contents = *NewNullableContents(nil) }, nil, true},
		{"unset", func(i *VectorItem) {}, nil, false},
		{"UnsetContents", func(i *VectorItem) { i.SetContentsString("x"); i.UnsetContents() }, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			item := VectorItem{Id: "a", Vector: []float32{1, 0}}
			c.set(&item)
			got, present := sentContents(t, item)
			if present != c.present {
				t.Fatalf("document present = %v, want %v (got %v)", present, c.present, got)
			}
			if got != c.want {
				t.Errorf("sent document = %#v, want %#v", got, c.want)
			}
		})
	}
}

func TestContentsGettersKeepTheirOldShape(t *testing.T) {
	s := "hello"
	item := VectorItem{Id: "a"}
	if item.HasContents() {
		t.Error("HasContents on a fresh item")
	}
	item.SetContents(Contents{String: &s})
	if got := item.GetContents(); got.String == nil || *got.String != "hello" || got.Bytes != nil {
		t.Errorf("GetContents = %+v, want String hello", got)
	}
	if got, ok := item.GetContentsOk(); !ok || got == nil || *got.String != "hello" {
		t.Errorf("GetContentsOk = %+v, %v", got, ok)
	}
	item.SetContentsNil()
	if got, ok := item.GetContentsOk(); !ok || got != nil {
		t.Errorf("after SetContentsNil, GetContentsOk = %+v, %v; want nil, true", got, ok)
	}
	if got := item.GetContents(); got.String != nil || got.Bytes != nil {
		t.Errorf("GetContents of null = %+v, want zero", got)
	}
}

// An item read back from JSON carries its contents as String, as before.
func TestVectorItemJSONRoundTrip(t *testing.T) {
	var item VectorItem
	if err := json.Unmarshal([]byte(`{"id":"a","vector":[1,2],"contents":"text","metadata":{"k":"v"}}`), &item); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if c := item.GetContents(); c.String == nil || *c.String != "text" || c.Bytes != nil {
		t.Errorf("contents = %+v, want String text", c)
	}
	out, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if string(out) != `{"contents":"text","id":"a","metadata":{"k":"v"},"vector":[1,2]}` {
		t.Errorf("Marshal = %s", out)
	}
	if err := json.Unmarshal([]byte(`{"vector":[1]}`), &item); err == nil {
		t.Error("an item without an id unmarshalled")
	}
}

// With both fields set, Bytes are sent, but an invalid String is still refused.
func TestUpsertRejectsInvalidUTF8InEitherContentsField(t *testing.T) {
	srv, _ := recordServer(t, 200, `{"status":"success","message":"ok"}`)
	index, _ := keyedCollection(t, srv.URL)
	good, bad := []byte("ok"), string([]byte{0xff})
	item := VectorItem{Id: "a", Vector: []float32{1, 0}}
	item.SetContents(Contents{Bytes: &good, String: &bad})
	err := index.Upsert(context.Background(), VectorItems{item})
	var verr *ValidationError
	if !errors.As(err, &verr) || !errors.Is(err, ErrContentsNotUTF8) {
		t.Errorf("err = %v, want ValidationError wrapping ErrContentsNotUTF8", err)
	}
}

// Decoding a string into Contents that held Bytes leaves only the String.
func TestContentsUnmarshalClearsBytes(t *testing.T) {
	b := []byte("old")
	c := Contents{Bytes: &b}
	if err := json.Unmarshal([]byte(`"new"`), &c); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if c.Bytes != nil || c.String == nil || *c.String != "new" {
		t.Errorf("contents = %+v, want only String new", c)
	}
}
