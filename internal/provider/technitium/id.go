package technitium

import (
	"encoding/base64"
	"encoding/json"
	"errors"
)

// recordKey is everything needed to address and rewrite a record. Technitium
// has no record IDs: a record is identified by name, type and value, and an
// update must resend its TTL and disabled flag.
type recordKey struct {
	Type     string `json:"t"`
	Name     string `json:"n"`
	Value    string `json:"v"`
	TTL      int    `json:"ttl"`
	Disabled bool   `json:"d,omitempty"`
}

// encodeID turns a record key into the opaque dns.Record.ID.
func encodeID(k recordKey) string {
	b, _ := json.Marshal(k) // a struct of strings, ints and bools always marshals
	return base64.RawURLEncoding.EncodeToString(b)
}

// decodeID reverses encodeID.
func decodeID(id string) (recordKey, error) {
	var k recordKey
	b, err := base64.RawURLEncoding.DecodeString(id)
	if err == nil {
		err = json.Unmarshal(b, &k)
	}
	if err == nil && (k.Type == "" || k.Name == "") {
		err = errors.New("missing type or name")
	}
	if err != nil {
		return recordKey{}, &DataError{Operation: "decode", DataType: "record id", Err: err}
	}
	return k, nil
}
