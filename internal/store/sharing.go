package store

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/mschulkind-oss/flapboard/internal/model"
)

// SharingFileName is the hub-administrator-edited sidecar beside project.yaml.
// No binary writes it: UpdateProject and AdoptProject only touch project.yaml.
const SharingFileName = "sharing.yaml"

// ErrSharingInvalid wraps read, YAML syntax and type errors in sharing.yaml.
// Callers fail closed to public-only views for non-owners.
var ErrSharingInvalid = errors.New("sharing.yaml is invalid")

// LoadSharing reads <store>/<project>/sharing.yaml. A missing file returns (nil, nil),
// which means today's behavior. Any other failure wraps ErrSharingInvalid. An invalid
// roadmap_source is not a load error; the resolver reports it.
func (s *MarkdownStore) LoadSharing(project string) (*model.SharingConfig, error) {
	if err := model.ValidateProjectSlug(project); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(s.root, project, SharingFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: read: %v", ErrSharingInvalid, err)
	}
	// Exactly one YAML document: a valid first document followed by malformed
	// or extra content must fail closed, not be silently ignored.
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var cfg model.SharingConfig
	if err := dec.Decode(&cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return &cfg, nil
		}
		return nil, fmt.Errorf("%w: %v", ErrSharingInvalid, err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err == nil {
		return nil, fmt.Errorf("%w: more than one YAML document", ErrSharingInvalid)
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: %v", ErrSharingInvalid, err)
	}
	return &cfg, nil
}
