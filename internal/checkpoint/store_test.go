package checkpoint

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStorePersistenceAndDuplicateSave(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "checkpoints")
	store, err := NewStore(directory)
	if err != nil {
		t.Fatal(err)
	}

	data := makeArchive(t,
		archiveEntry{name: "workspace/", kind: tar.TypeDir},
		archiveEntry{
			name:    "workspace/demo.txt",
			kind:    tar.TypeReg,
			content: "version-1\n",
		},
	)

	id, err := store.Save(data)
	if err != nil {
		t.Fatal(err)
	}

	digest := sha256.Sum256(data)
	wantID := hex.EncodeToString(digest[:])
	if id != wantID {
		t.Fatalf("ID = %q, want %q", id, wantID)
	}

	// A new store instance must load the persisted bytes.
	reopened, err := NewStore(directory)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := reopened.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(loaded, data) {
		t.Fatal("loaded archive differs from saved archive")
	}

	secondID, err := store.Save(data)
	if err != nil {
		t.Fatal(err)
	}
	if secondID != id {
		t.Fatalf("duplicate save returned different ID: %q", secondID)
	}

	files, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name() != id+".tar" {
		t.Fatalf("unexpected store contents: %v", files)
	}
}

func TestStoreDetectsChangedFileContents(t *testing.T) {
	directory := t.TempDir()
	store, err := NewStore(directory)
	if err != nil {
		t.Fatal(err)
	}

	data := makeArchive(t,
		archiveEntry{name: "workspace/", kind: tar.TypeDir},
		archiveEntry{
			name:    "workspace/demo.txt",
			kind:    tar.TypeReg,
			content: "version-1\n",
		},
	)

	id, err := store.Save(data)
	if err != nil {
		t.Fatal(err)
	}

	changed := bytes.Replace(
		data, []byte("version-1"), []byte("version-2"), 1,
	)
	if bytes.Equal(changed, data) {
		t.Fatal("test mutation did not change the archive")
	}

	// Changing payload bytes leaves this archive structurally valid.
	if err := ValidateArchive(changed); err != nil {
		t.Fatalf("test mutation damaged archive structure: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(directory, id+".tar"), changed, 0o600,
	); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(id)
	if !errors.Is(err, ErrCheckpointCorrupt) {
		t.Errorf("error = %v, want ErrCheckpointCorrupt", err)
	}
	if loaded != nil {
		t.Error("corrupt checkpoint returned data")
	}
}

func TestStoreRejectsInvalidIDs(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		id   string
	}{
		{name: "empty"},
		{name: "traversal", id: "../outside"},
		{name: "absolute path", id: "/tmp/checkpoint"},
		{name: "uppercase", id: strings.Repeat("A", 64)},
		{name: "nonhex", id: strings.Repeat("g", 64)},
		{name: "63 characters", id: strings.Repeat("a", 63)},
		{name: "65 characters", id: strings.Repeat("a", 65)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := store.Load(tt.id)
			if !errors.Is(err, ErrInvalidCheckpointID) {
				t.Errorf("error = %v, want ErrInvalidCheckpointID", err)
			}
			if data != nil {
				t.Error("invalid ID returned data")
			}
		})
	}
}

func TestStoreLoadFileErrors(t *testing.T) {
	tests := []struct {
		name    string
		wantErr error
	}{
		{name: "missing", wantErr: ErrCheckpointNotFound},
		{name: "directory", wantErr: ErrCheckpointCorrupt},
		{name: "oversized", wantErr: ErrCheckpointCorrupt},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			directory := t.TempDir()
			store, err := NewStore(directory)
			if err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("a", 64)
			filename := filepath.Join(directory, id+".tar")
			switch tt.name {
			case "directory":
				if err := os.Mkdir(filename, 0o700); err != nil {
					t.Fatal(err)
				}
			case "oversized":
				file, err := os.Create(filename)
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				if err := file.Truncate(maxArchiveBytes + 1); err != nil {
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
			}

			data, err := store.Load(id)
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("error = %v, want %v", err, tt.wantErr)
			}
			if data != nil {
				t.Error("failed load returned data")
			}
		})
	}
}

func TestStoreRejectsInvalidArchiveWithMatchingHash(t *testing.T) {
	directory := t.TempDir()
	store, err := NewStore(directory)
	if err != nil {
		t.Fatal(err)
	}

	data := []byte("these bytes are not a tar archive")
	digest := sha256.Sum256(data)
	id := hex.EncodeToString(digest[:])
	if err := os.WriteFile(filepath.Join(directory, id+".tar"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := store.Load(id)
	if !errors.Is(err, ErrCheckpointCorrupt) {
		t.Errorf("error = %v, want ErrCheckpointCorrupt", err)
	}
	if !errors.Is(err, ErrInvalidArchive) {
		t.Errorf("archive validation error was lost: %v", err)
	}
	if loaded != nil {
		t.Error("invalid archive returned data")
	}
}

func TestStoreSavePublicationFailureCleansTemporaryFile(t *testing.T) {
	directory := t.TempDir()
	store, err := NewStore(directory)
	if err != nil {
		t.Fatal(err)
	}
	data := makeArchive(t, archiveEntry{name: "workspace/", kind: tar.TypeDir})
	digest := sha256.Sum256(data)
	id := hex.EncodeToString(digest[:])
	destination := filepath.Join(directory, id+".tar")
	// A file cannot be renamed over this directory on the target Linux host.
	if err := os.Mkdir(destination, 0o700); err != nil {
		t.Fatal(err)
	}

	savedID, err := store.Save(data)
	if err == nil || savedID != "" {
		t.Fatalf("Save = %q, %v; want empty ID and error", savedID, err)
	}
	files, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name() != id+".tar" || !files[0].IsDir() {
		t.Fatalf("unexpected contents after failed Save: %v", files)
	}
}

func TestStoreSaveRejectsInvalidArchiveWithoutWriting(t *testing.T) {
	directory := t.TempDir()
	store, err := NewStore(directory)
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.Save([]byte("not a tar archive"))
	if id != "" || !errors.Is(err, ErrInvalidArchive) {
		t.Errorf("Save = %q, %v; want empty ID and ErrInvalidArchive", id, err)
	}
	files, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("invalid archive created files: %v", files)
	}
}

func TestNewStoreInvalidDirectory(t *testing.T) {
	if _, err := NewStore(""); err == nil {
		t.Error("empty store directory accepted")
	}
	filename := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(filename, []byte("existing file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(filepath.Join(filename, "checkpoints")); err == nil {
		t.Error("store accepted a regular file as a parent directory")
	}
}
