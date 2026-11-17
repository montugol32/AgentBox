package checkpoint

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

var (
	ErrInvalidCheckpointID = errors.New("invalid checkpoint ID")
	ErrCheckpointNotFound  = errors.New("checkpoint not found")
	ErrCheckpointCorrupt   = errors.New("checkpoint is corrupt")
)

type Store struct {
	directory string
}

func NewStore(directory string) (*Store, error) {
	if directory == "" {
		return nil, fmt.Errorf("checkpoint directory must not be empty")
	}

	absolute, err := filepath.Abs(directory)
	if err != nil {
		return nil, fmt.Errorf("resolve checkpoint directory: %w", err)
	}

	if err := os.MkdirAll(absolute, 0o700); err != nil {
		return nil, fmt.Errorf("create checkpoint directory: %w", err)
	}

	return &Store{directory: absolute}, nil
}

func (s *Store) Save(data []byte) (string, error) {
	if err := ValidateArchive(data); err != nil {
		return "", err
	}

	digest := sha256.Sum256(data)
	id := hex.EncodeToString(digest[:])

	temporary, err := os.CreateTemp(s.directory, ".checkpoint-*")
	if err != nil {
		return "", fmt.Errorf("create temporary checkpoint: %w", err)
	}

	temporaryPath := temporary.Name()

	defer func() {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
	}()

	if _, err := temporary.Write(data); err != nil {
		return "", fmt.Errorf("write checkpoint: %w", err)
	}

	if err := temporary.Sync(); err != nil {
		return "", fmt.Errorf("sync checkpoint: %w", err)
	}

	if err := temporary.Close(); err != nil {
		return "", fmt.Errorf("close checkpoint: %w", err)
	}

	destination := filepath.Join(s.directory, id+".tar")

	if err := os.Rename(temporaryPath, destination); err != nil {
		return "", fmt.Errorf("publish checkpoint: %w", err)
	}

	return id, nil
}

func validCheckpointID(id string) bool {
	if len(id) != sha256.Size*2 {
		return false
	}

	for _, ch := range id {
		if !((ch >= '0' && ch <= '9') ||
			(ch >= 'a' && ch <= 'f')) {
			return false
		}
	}

	return true
}

func (s *Store) Load(id string) ([]byte, error) {
	if !validCheckpointID(id) {
		return nil, ErrInvalidCheckpointID
	}

	filename := filepath.Join(s.directory, id+".tar")

	file, err := os.Open(filename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrCheckpointNotFound, id)
		}
		return nil, fmt.Errorf("open checkpoint %s: %w", id, err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat checkpoint %s: %w", id, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: checkpoint is not a regular file",
			ErrCheckpointCorrupt)
	}

	data, err := io.ReadAll(io.LimitReader(file, maxArchiveBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read checkpoint %s: %w", id, err)
	}

	if len(data) > maxArchiveBytes {
		return nil, fmt.Errorf("%w: archive exceeds size limit",
			ErrCheckpointCorrupt)
	}

	digest := sha256.Sum256(data)
	actualID := hex.EncodeToString(digest[:])

	if actualID != id {
		return nil, fmt.Errorf("%w: SHA-256 mismatch",
			ErrCheckpointCorrupt)
	}

	if err := ValidateArchive(data); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCheckpointCorrupt, err)
	}

	return data, nil
}
