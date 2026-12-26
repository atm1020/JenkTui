package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"
)

// Limits for the v1 default exporter. The manifest is outside the payload budget.
const (
	inspectSchema      = "1.0.0"
	inspectMaxArtifact = 256 << 10
	inspectMaxBundle   = 1 << 20
)

var errMissingObservation = errors.New("missing observation")

type inspectArtifact struct {
	Path      string `json:"path"`
	Size      int64  `json:"size_bytes"`
	SHA       string `json:"sha256"`
	Truncated bool   `json:"truncated"`
	Redacted  bool   `json:"redacted"`
}

// Read only the fields the inspector uses. Unrelated manifest metadata does not
// grant authority to open paths or change how the inspector runs.
type inspectManifest struct {
	Schema   string `json:"schema_version"`
	ID       string `json:"bundle_id"`
	Status   string `json:"status"`
	Scenario struct {
		ID string `json:"id"`
	} `json:"scenario"`
	Classification struct {
		Category string `json:"category"`
	} `json:"classification"`
	Expected  string            `json:"expected"`
	Actual    string            `json:"actual"`
	Artifacts []inspectArtifact `json:"artifacts"`
}

type inspectBundle struct {
	root     *os.Root
	manifest inspectManifest
	index    map[string]inspectArtifact
}

func openInspectBundle(dir string) (*inspectBundle, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open bundle directory: %q", err.Error())
	}
	bundle, err := loadInspectBundle(root)
	if err != nil {
		_ = root.Close()
	}
	return bundle, err
}

func loadInspectBundle(root *os.Root) (*inspectBundle, error) {
	data, err := readInspectFile(root, "manifest.json")
	if err != nil {
		return nil, err
	}
	var m inspectManifest
	if !utf8.Valid(data) || json.Unmarshal(data, &m) != nil {
		return nil, errors.New("manifest.json: invalid UTF-8 or JSON manifest")
	}
	if m.Schema != inspectSchema {
		return nil, fmt.Errorf("manifest.json: unsupported schema_version %q (want %s)", m.Schema, inspectSchema)
	}
	if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.Scenario.ID) == "" ||
		strings.TrimSpace(m.Status) == "" || strings.TrimSpace(m.Classification.Category) == "" {
		return nil, errors.New("manifest.json: missing bundle, scenario, status or classification identity")
	}
	b := &inspectBundle{root: root, manifest: m, index: make(map[string]inspectArtifact, len(m.Artifacts))}
	var total int64
	for _, a := range m.Artifacts {
		if !fs.ValidPath(a.Path) || a.Path == "." || strings.ContainsAny(a.Path, "\\\x00") {
			return nil, fmt.Errorf("manifest.json: invalid artifact path %q", a.Path)
		}
		if _, ok := b.index[a.Path]; ok {
			return nil, fmt.Errorf("manifest.json: duplicate artifact %q", a.Path)
		}
		if a.Size < 0 || a.Size > inspectMaxArtifact {
			return nil, fmt.Errorf("manifest.json: invalid artifact size for %q", a.Path)
		}
		total += a.Size
		if total > inspectMaxBundle {
			return nil, errors.New("manifest.json: artifact sizes exceed 1 MiB bundle limit")
		}
		if a.SHA != "" {
			digest, err := hex.DecodeString(a.SHA)
			// The v1 writer exports the first eight bytes of SHA-256.
			if err != nil || len(digest) != 8 {
				return nil, fmt.Errorf("manifest.json: invalid artifact checksum for %q", a.Path)
			}
		}
		b.index[a.Path] = a
	}
	return b, nil
}

// artifact is called only with fixed inspector paths, never a path from the
// manifest or an event. Missing evidence is distinct from a corrupt artifact.
func (b *inspectBundle) artifact(name string) ([]byte, inspectArtifact, error) {
	a, ok := b.index[name]
	if !ok {
		return nil, a, fmt.Errorf("%w: %s is not listed in the manifest", errMissingObservation, name)
	}
	data, err := readInspectFile(b.root, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, a, fmt.Errorf("%w: %s is absent", errMissingObservation, name)
	}
	if err != nil {
		return nil, a, err
	}
	if int64(len(data)) != a.Size {
		return nil, a, fmt.Errorf("%s: artifact size does not match manifest", name)
	}
	if a.SHA != "" {
		digest := sha256.Sum256(data)
		if !strings.EqualFold(a.SHA, hex.EncodeToString(digest[:8])) {
			return nil, a, fmt.Errorf("%s: artifact checksum does not match manifest", name)
		}
	}
	return data, a, nil
}

func readInspectFile(root *os.Root, name string) ([]byte, error) {
	// Refuse symlinked directories and files. os.Root also contains path
	// resolution if the directory is changed between validation and open.
	if dir := path.Dir(name); dir != "." {
		info, err := root.Lstat(dir)
		if err != nil {
			return nil, inspectFileError(name, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%s: artifact parent is not a real directory", name)
		}
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, inspectFileError(name, err)
	}
	if err := validateInspectFile(name, info); err != nil {
		return nil, err
	}
	f, err := root.OpenFile(name, inspectReadFlags, 0)
	if err != nil {
		return nil, inspectFileError(name, err)
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, inspectFileError(name, err)
	}
	if !os.SameFile(info, opened) {
		return nil, fmt.Errorf("%s: file changed during open", name)
	}
	if err := validateInspectFile(name, opened); err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(f, inspectMaxArtifact+1))
	if err != nil {
		return nil, inspectFileError(name, err)
	}
	if len(data) > inspectMaxArtifact {
		return nil, fmt.Errorf("%s: exceeds 256 KiB file limit", name)
	}
	return data, nil
}

func validateInspectFile(name string, info fs.FileInfo) error {
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", name)
	}
	if info.Size() > inspectMaxArtifact {
		return fmt.Errorf("%s: exceeds 256 KiB file limit", name)
	}
	return nil
}

func inspectFileError(name string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	return fmt.Errorf("%s: %q", name, err.Error())
}
