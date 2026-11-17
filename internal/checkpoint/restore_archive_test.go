package checkpoint

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestPrepareRestoreArchiveMetadataAndPayload(t *testing.T) {
	entries := []struct {
		name     string
		kind     byte
		mode     int64
		wantMode int64
		payload  string
	}{
		{name: "workspace/", kind: tar.TypeDir, mode: 0o7777, wantMode: 0o755},
		{name: "workspace/src/", kind: tar.TypeDir, mode: 0o1700, wantMode: 0o755},
		{name: "workspace/src/main.c", kind: tar.TypeReg, mode: 0o6666, wantMode: 0o644, payload: "int main(void) { return 0; }\n"},
		{name: "workspace/run.sh", kind: tar.TypeReg, mode: 0o7755, wantMode: 0o755, payload: "#!/bin/sh\necho hello\n"},
		{name: "workspace/owner-exec", kind: tar.TypeReg, mode: 0o100, wantMode: 0o744, payload: "owner"},
		{name: "workspace/group-exec", kind: tar.TypeReg, mode: 0o10, wantMode: 0o654, payload: "group"},
		{name: "workspace/other-exec", kind: tar.TypeReg, mode: 0o1, wantMode: 0o645, payload: "other"},
		{name: "workspace/empty", kind: tar.TypeReg, mode: 0o600, wantMode: 0o644},
	}
	var source bytes.Buffer
	writer := tar.NewWriter(&source)
	for _, entry := range entries {
		header := &tar.Header{
			Name: entry.name, Typeflag: entry.kind, Mode: entry.mode,
			Uid: 0, Gid: 0, Uname: "root", Gname: "root",
			ModTime:    time.Unix(1700000000, 123),
			AccessTime: time.Unix(1700000001, 456), ChangeTime: time.Unix(1700000002, 789),
			Format:     tar.FormatPAX,
			Xattrs:     map[string]string{"user.fixture": "original-value"},
			PAXRecords: map[string]string{"comment": "source-only metadata"},
		}
		if entry.kind == tar.TypeReg {
			header.Size = int64(len(entry.payload))
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(writer, entry.payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	input := source.Bytes()
	original := bytes.Clone(input)
	// Verify the fixture actually serialized the metadata being tested.
	first, err := tar.NewReader(bytes.NewReader(input)).Next()
	if err != nil {
		t.Fatal(err)
	}
	if first.Uname != "root" || len(first.Xattrs) == 0 || first.PAXRecords["comment"] == "" {
		t.Fatal("test archive did not retain source metadata")
	}

	prepared, err := PrepareRestoreArchive(input)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(input, original) {
		t.Error("preparing restoration changed the input archive")
	}
	if err := ValidateArchive(prepared); err != nil {
		t.Fatalf("prepared archive is invalid: %v", err)
	}
	reader := tar.NewReader(bytes.NewReader(prepared))
	for _, entry := range entries {
		header, err := reader.Next()
		if err != nil {
			t.Fatal(err)
		}
		if header.Name != entry.name || header.Typeflag != entry.kind || header.Mode != entry.wantMode {
			t.Errorf("entry = %q, type %d, mode %o; want %q, type %d, mode %o",
				header.Name, header.Typeflag, header.Mode, entry.name, entry.kind, entry.wantMode)
		}
		if header.Uid != 65534 || header.Gid != 65534 || header.Uname != "" || header.Gname != "" {
			t.Errorf("unexpected ownership for %q: uid=%d gid=%d uname=%q gname=%q",
				header.Name, header.Uid, header.Gid, header.Uname, header.Gname)
		}
		if !header.ModTime.Equal(time.Unix(0, 0)) || !header.AccessTime.IsZero() || !header.ChangeTime.IsZero() {
			t.Errorf("source timestamps survived for %q", header.Name)
		}
		if len(header.Xattrs) != 0 || len(header.PAXRecords) != 0 || header.Linkname != "" {
			t.Errorf("source extended metadata survived for %q", header.Name)
		}
		payload, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		if string(payload) != entry.payload || header.Size != int64(len(entry.payload)) {
			t.Errorf("payload or size changed for %q", entry.name)
		}
	}
	if _, err := reader.Next(); err != io.EOF {
		t.Errorf("unexpected extra entry or ending error: %v", err)
	}
	// Normalizing already prepared bytes should produce the same archive.
	again, err := PrepareRestoreArchive(prepared)
	if err != nil || !bytes.Equal(again, prepared) {
		t.Errorf("preparation is not idempotent: %v", err)
	}
}

func TestPrepareRestoreArchiveLongNames(t *testing.T) {
	for _, format := range []tar.Format{tar.FormatPAX, tar.FormatGNU} {
		t.Run(format.String(), func(t *testing.T) {
			name := "workspace/" + strings.Repeat("a", 150)
			input := makeArchive(t,
				archiveEntry{name: "workspace/", kind: tar.TypeDir},
				archiveEntry{name: name, kind: tar.TypeReg, content: "long-path payload", format: format},
			)
			prepared, err := PrepareRestoreArchive(input)
			if err != nil {
				t.Fatal(err)
			}
			if err := ValidateArchive(prepared); err != nil {
				t.Fatal(err)
			}
			reader := tar.NewReader(bytes.NewReader(prepared))
			if _, err := reader.Next(); err != nil {
				t.Fatal(err)
			}
			header, err := reader.Next()
			if err != nil {
				t.Fatal(err)
			}
			payload, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			if header.Name != name || string(payload) != "long-path payload" {
				t.Error("long filename or payload changed")
			}
			if header.Uid != 65534 || header.Gid != 65534 {
				t.Error("long filename entry did not receive normalized ownership")
			}
		})
	}
}

func TestPrepareRestoreArchiveRejectsInvalidInput(t *testing.T) {
	root := archiveEntry{name: "workspace/", kind: tar.TypeDir}
	valid := makeArchive(t, root)
	tests := []struct {
		name string
		data []byte
	}{
		{name: "nil"},
		{name: "not tar", data: []byte("not a tar archive")},
		{name: "missing ending", data: valid[:len(valid)-1024]},
		{name: "traversal", data: makeArchive(t, root, archiveEntry{name: "workspace/../escape", kind: tar.TypeReg})},
		{name: "symbolic link", data: makeArchive(t, root, archiveEntry{name: "workspace/link", kind: tar.TypeSymlink, link: "/etc"})},
		{name: "duplicate root", data: makeArchive(t, root, root)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			prepared, err := PrepareRestoreArchive(tt.data)
			if !errors.Is(err, ErrInvalidArchive) || prepared != nil {
				t.Errorf("result = %d bytes, %v; want nil data and ErrInvalidArchive", len(prepared), err)
			}
		})
	}
}

func TestPrepareRestoreArchiveRejectsOutputGrowth(t *testing.T) {
	// GNU can encode this name in one payload block. The new PAX record
	// needs two, so normalizing an exact-limit archive adds another block.
	name := "workspace/" + strings.Repeat("a", 501)
	input := makeArchive(t,
		archiveEntry{name: "workspace/", kind: tar.TypeDir},
		archiveEntry{
			name: name, kind: tar.TypeReg, format: tar.FormatGNU,
			content: strings.Repeat("x", maxArchiveBytes-3072),
		},
	)
	if len(input) != maxArchiveBytes {
		t.Fatalf("input length = %d, want %d", len(input), maxArchiveBytes)
	}
	if err := ValidateArchive(input); err != nil {
		t.Fatalf("test source is invalid: %v", err)
	}
	prepared, err := PrepareRestoreArchive(input)
	if !errors.Is(err, ErrInvalidArchive) || prepared != nil {
		t.Errorf("result = %d bytes, %v; want nil data and ErrInvalidArchive", len(prepared), err)
	}
}
