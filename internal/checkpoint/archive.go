package checkpoint

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

var ErrInvalidArchive = errors.New("invalid workspace archive")

const (
	maxArchiveBytes   = 10 << 20
	maxArchiveEntries = 1000
)

func validateWorkspacePath(name string) error {
	if name == "" ||
		strings.ContainsRune(name, '\\') ||
		strings.ContainsRune(name, 0) ||
		path.IsAbs(name) {
		return fmt.Errorf("%w: invalid path %q", ErrInvalidArchive, name)
	}

	// Docker includes a trailing slash on directory entries.
	normalized := strings.TrimSuffix(name, "/")

	// Reject traversal, repeated separators, and dot components.
	if path.Clean(normalized) != normalized {
		return fmt.Errorf("%w: noncanonical path %q", ErrInvalidArchive, name)
	}

	if normalized != "workspace" &&
		!strings.HasPrefix(normalized, "workspace/") {
		return fmt.Errorf("%w: path outside workspace: %q",
			ErrInvalidArchive, name)
	}

	return nil
}

// ValidateArchive checks structure and supported entry types without extracting
// files. Restoration must separately control ownership, permissions, and metadata.
func ValidateArchive(data []byte) error {
	if len(data) == 0 || len(data) > maxArchiveBytes || len(data)%512 != 0 {
		return fmt.Errorf("%w: invalid archive size", ErrInvalidArchive)
	}

	input := bytes.NewReader(data)
	reader := tar.NewReader(input)
	entries := make(map[string]bool)
	var totalFileBytes int64

	for {
		beforeNext := input.Len()
		header, err := reader.Next()
		if err == io.EOF {
			end := len(data) - input.Len()
			consumed := beforeNext - input.Len()
			// Only file padding (at most 511 bytes) and two zero blocks may
			// follow the final entry. This also rejects orphan PAX metadata.
			if consumed < 1024 || consumed >= 1536 ||
				len(bytes.Trim(data[end-1024:end], "\x00")) != 0 {
				return fmt.Errorf("%w: missing or invalid archive ending", ErrInvalidArchive)
			}
			if len(bytes.Trim(data[end:], "\x00")) != 0 {
				return fmt.Errorf("%w: unexpected trailing data", ErrInvalidArchive)
			}
			break
		}
		if err != nil {
			return fmt.Errorf("%w: read header: %v", ErrInvalidArchive, err)
		}
		if err := validateWorkspacePath(header.Name); err != nil {
			return err
		}

		name := strings.TrimSuffix(header.Name, "/")
		if _, exists := entries[name]; exists {
			return fmt.Errorf("%w: duplicate path %q", ErrInvalidArchive, name)
		}
		if len(entries) >= maxArchiveEntries {
			return fmt.Errorf("%w: too many entries", ErrInvalidArchive)
		}

		isDirectory := false
		switch header.Typeflag {
		case tar.TypeDir:
			isDirectory = true
			if header.Size != 0 {
				return fmt.Errorf("%w: directory has file data", ErrInvalidArchive)
			}
		case tar.TypeReg, tar.TypeRegA:
			if strings.HasSuffix(header.Name, "/") {
				return fmt.Errorf("%w: regular file has directory path", ErrInvalidArchive)
			}
		default:
			return fmt.Errorf("%w: unsupported entry type for %q", ErrInvalidArchive, name)
		}
		if name == "workspace" && !isDirectory {
			return fmt.Errorf("%w: workspace root must be a directory", ErrInvalidArchive)
		}
		if header.Size < 0 || header.Size > int64(maxArchiveBytes)-totalFileBytes {
			return fmt.Errorf("%w: expanded file size exceeds limit", ErrInvalidArchive)
		}
		totalFileBytes += header.Size
		if _, err := io.Copy(io.Discard, reader); err != nil {
			return fmt.Errorf("%w: read file %q: %v", ErrInvalidArchive, name, err)
		}
		entries[name] = isDirectory
	}

	if isDirectory, exists := entries["workspace"]; !exists || !isDirectory {
		return fmt.Errorf("%w: missing workspace root", ErrInvalidArchive)
	}
	for name := range entries {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if isDirectory, exists := entries[parent]; exists && !isDirectory {
				return fmt.Errorf("%w: parent %q is a regular file", ErrInvalidArchive, parent)
			}
		}
	}
	return nil
}
