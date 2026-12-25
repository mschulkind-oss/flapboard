package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
)

// humanRankField is the decoded human_rank member of a request body. Set is true when the key was
// present; Value is nil for an explicit JSON null, which clears the rank. Only JSON integers that fit
// int64 are accepted, so floats, booleans, strings, arrays and objects are rejected.
type humanRankField struct {
	Set   bool
	Value *int64
}

// UnmarshalJSON decodes a strict integer or null. The receiver is set even for null so presence is kept.
func (f *humanRankField) UnmarshalJSON(b []byte) error {
	f.Set = true
	trimmed := bytes.TrimSpace(b)
	if bytes.Equal(trimmed, []byte("null")) {
		f.Value = nil
		return nil
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return fmt.Errorf("human_rank must be an integer or null")
	}
	f.Value = &n
	return nil
}

var _ json.Unmarshaler = (*humanRankField)(nil)
