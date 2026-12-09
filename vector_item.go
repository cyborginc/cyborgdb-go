package cyborgdb

import (
	"bytes"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/cyborginc/cyborgdb-go/internal"
)

// The contract carries a vector's contents as a plain UTF-8 string. Earlier
// releases exposed them as Contents, a bytes-or-string value, through a
// VectorItem that was the generated model itself. VectorItem is now a
// hand-written type with that same surface, converted to the generated wire
// model when upserted, so code written against those releases compiles and
// behaves as before while the wire stays a string.

// errContentsNotUTF8Marshal is what marshaling Contents returns for bytes that
// are not valid UTF-8, worded as before.
var errContentsNotUTF8Marshal = errors.New("contents must be valid UTF-8")

// errContentsNotString and errVectorItemNoID word decode failures as the
// generated models did.
var (
	errContentsNotString = errors.New("data failed to match schemas in anyOf(Contents)")
	errVectorItemNoID    = errors.New("no value given for required property id")
)

// Contents is a VectorItem's text or byte contents; set exactly one of String
// or Bytes. For text, item.SetContentsString(s) is the shorthand. Either way it
// must be valid UTF-8: Bytes are sent as their text, not base64. With neither
// set, the contents are null.
type Contents struct {
	Bytes  *[]byte
	String *string
}

// UnmarshalJSON reads contents as a string; null or empty leaves both unset.
func (dst *Contents) UnmarshalJSON(data []byte) error {
	if string(data) == "" || string(data) == "{}" || string(data) == "null" {
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		dst.Bytes, dst.String = nil, &s
		return nil
	}
	return errContentsNotString
}

// MarshalJSON writes contents as a JSON string: Bytes as their UTF-8 text,
// rejected if they are not valid UTF-8, and null when neither is set.
func (src Contents) MarshalJSON() ([]byte, error) {
	text, ok, err := src.text()
	if err != nil {
		return nil, err
	}
	if !ok {
		return []byte("null"), nil
	}
	return json.Marshal(text)
}

// text is the string the contents go out as. ok is false when neither field is
// set, which goes out as null. Bytes win when both are set, as before.
func (src Contents) text() (text string, ok bool, err error) {
	switch {
	case src.Bytes != nil:
		if !utf8.Valid(*src.Bytes) {
			return "", false, errContentsNotUTF8Marshal
		}
		return string(*src.Bytes), true, nil
	case src.String != nil:
		return *src.String, true, nil
	}
	return "", false, nil
}

// NullableContents is the Contents field of a VectorItem: unset (omitted),
// set to nil (null), or set to a value.
type NullableContents struct {
	value *Contents
	isSet bool
}

// Get returns the contents, nil when unset or null.
func (v NullableContents) Get() *Contents { return v.value }

// Set sets the contents; nil means an explicit null.
func (v *NullableContents) Set(val *Contents) { v.value = val; v.isSet = true }

// IsSet reports whether the contents were set, including to null.
func (v NullableContents) IsSet() bool { return v.isSet }

// Unset clears the contents so they are omitted.
func (v *NullableContents) Unset() { v.value = nil; v.isSet = false }

// NewNullableContents returns NullableContents set to val.
func NewNullableContents(val *Contents) *NullableContents {
	return &NullableContents{value: val, isSet: true}
}

// MarshalJSON writes the contents, or null.
func (v NullableContents) MarshalJSON() ([]byte, error) { return json.Marshal(v.value) }

// UnmarshalJSON reads the contents and marks them set.
func (v *NullableContents) UnmarshalJSON(src []byte) error {
	v.isSet = true
	return json.Unmarshal(src, &v.value)
}

// VectorItem represents a single vector with ID, vector data, and optional
// metadata. time.Time values in Metadata are sent as epoch milliseconds; see
// the package documentation on datetimes.
type VectorItem struct {
	Id       string                 `json:"id"`
	Vector   []float32              `json:"vector,omitempty"`
	Contents NullableContents       `json:"contents,omitempty"`
	Metadata map[string]interface{} `json:"metadata,omitempty"`
}

// GetId returns the Id field value.
func (o *VectorItem) GetId() string {
	if o == nil {
		return ""
	}
	return o.Id
}

// GetIdOk returns a pointer to the Id field value and true, or nil and false
// on a nil item.
func (o *VectorItem) GetIdOk() (*string, bool) {
	if o == nil {
		return nil, false
	}
	return &o.Id, true
}

// SetId sets the Id field value.
func (o *VectorItem) SetId(v string) { o.Id = v }

// GetVector returns the Vector field value, nil if not set.
func (o *VectorItem) GetVector() []float32 {
	if o == nil {
		return nil
	}
	return o.Vector
}

// GetVectorOk returns the Vector field value and whether it is set.
func (o *VectorItem) GetVectorOk() ([]float32, bool) {
	if o == nil || o.Vector == nil {
		return nil, false
	}
	return o.Vector, true
}

// HasVector reports whether Vector is set.
func (o *VectorItem) HasVector() bool { return o != nil && o.Vector != nil }

// SetVector sets the Vector field value.
func (o *VectorItem) SetVector(v []float32) { o.Vector = v }

// GetContents returns the contents, or the zero Contents when unset or null.
func (o *VectorItem) GetContents() Contents {
	if o == nil || o.Contents.Get() == nil {
		return Contents{}
	}
	return *o.Contents.Get()
}

// GetContentsOk returns the contents and whether they were set. An explicit
// null returns nil, true.
func (o *VectorItem) GetContentsOk() (*Contents, bool) {
	if o == nil {
		return nil, false
	}
	return o.Contents.Get(), o.Contents.IsSet()
}

// HasContents reports whether the contents were set, including to null.
func (o *VectorItem) HasContents() bool { return o != nil && o.Contents.IsSet() }

// SetContents sets the contents.
func (o *VectorItem) SetContents(v Contents) { o.Contents.Set(&v) }

// SetContentsString sets the contents to a text string.
func (o *VectorItem) SetContentsString(s string) { o.SetContents(Contents{String: &s}) }

// SetContentsNil sets the contents to an explicit null.
func (o *VectorItem) SetContentsNil() { o.Contents.Set(nil) }

// UnsetContents clears the contents so they are omitted.
func (o *VectorItem) UnsetContents() { o.Contents.Unset() }

// GetMetadata returns the Metadata field value, nil if not set.
func (o *VectorItem) GetMetadata() map[string]interface{} {
	if o == nil {
		return nil
	}
	return o.Metadata
}

// GetMetadataOk returns the Metadata field value and whether it is set.
func (o *VectorItem) GetMetadataOk() (map[string]interface{}, bool) {
	if o == nil || o.Metadata == nil {
		return map[string]interface{}{}, false
	}
	return o.Metadata, true
}

// HasMetadata reports whether Metadata is set.
func (o *VectorItem) HasMetadata() bool { return o != nil && o.Metadata != nil }

// SetMetadata sets the Metadata field value.
func (o *VectorItem) SetMetadata(v map[string]interface{}) { o.Metadata = v }

// MarshalJSON writes the item as the service receives it.
func (o VectorItem) MarshalJSON() ([]byte, error) {
	toSerialize, err := o.ToMap()
	if err != nil {
		return []byte{}, err
	}
	return json.Marshal(toSerialize)
}

// ToMap returns the item's set fields keyed by their JSON names.
func (o VectorItem) ToMap() (map[string]interface{}, error) {
	toSerialize := map[string]interface{}{}
	toSerialize["id"] = o.Id
	if o.Vector != nil {
		toSerialize["vector"] = o.Vector
	}
	if o.Contents.IsSet() {
		toSerialize["contents"] = o.Contents.Get()
	}
	if o.Metadata != nil {
		toSerialize["metadata"] = o.Metadata
	}
	return toSerialize, nil
}

// UnmarshalJSON reads an item, requiring its id.
func (o *VectorItem) UnmarshalJSON(data []byte) error {
	var all map[string]interface{}
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	if _, ok := all["id"]; !ok {
		return errVectorItemNoID
	}
	type plain VectorItem
	var item plain
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&item); err != nil {
		return err
	}
	*o = VectorItem(item)
	return nil
}

// toWire converts the item to the generated request model, contents as their
// UTF-8 text. It fails with errContentsNotUTF8Marshal for invalid Bytes.
func (o VectorItem) toWire() (internal.VectorItem, error) {
	wire := internal.VectorItem{Id: o.Id, Vector: o.Vector, Metadata: o.Metadata}
	if !o.Contents.IsSet() {
		return wire, nil
	}
	c := o.Contents.Get()
	if c == nil {
		wire.SetContentsNil()
		return wire, nil
	}
	text, ok, err := c.text()
	switch {
	case err != nil:
		return wire, err
	case ok:
		wire.SetContents(text)
	default:
		wire.SetContentsNil()
	}
	return wire, nil
}
