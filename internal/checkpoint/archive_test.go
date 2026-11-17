package checkpoint

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type archiveEntry struct {
	name    string
	kind    byte
	content string
	link    string
	format  tar.Format
}

func makeArchive(t *testing.T, entries ...archiveEntry) []byte {
	t.Helper()
	var data bytes.Buffer
	writer := tar.NewWriter(&data)
	for _, entry := range entries {
		header := &tar.Header{
			Name: entry.name, Typeflag: entry.kind,
			Mode: 0o755, Linkname: entry.link, Format: entry.format,
		}
		if entry.kind == tar.TypeReg || entry.kind == tar.TypeRegA {
			header.Size = int64(len(entry.content))
		}
		if err := writer.WriteHeader(header); err != nil {
			t.Fatalf("build test archive: %v", err)
		}
		if entry.content != "" {
			if _, err := writer.Write([]byte(entry.content)); err != nil {
				t.Fatalf("write test payload: %v", err)
			}
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close test archive: %v", err)
	}
	return data.Bytes()
}

func TestValidateWorkspacePath(t *testing.T) {
	tests := []struct {
		name  string
		valid bool
	}{
		{"workspace", true}, {"workspace/", true},
		{"workspace/src/add.c", true}, {"workspace/.hidden", true},
		{"", false}, {"/workspace/file", false}, {"/etc/passwd", false},
		{"workspace/../etc/passwd", false}, {"workspace/..", false},
		{"workspace/./file", false}, {"./workspace/file", false},
		{"workspace//file", false}, {"workspace//", false},
		{"workspace-other/file", false}, {"other/file", false},
		{"workspace/a\\b", false}, {"workspace/a\x00b", false},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%q", tt.name), func(t *testing.T) {
			err := validateWorkspacePath(tt.name)
			if tt.valid && err != nil {
				t.Errorf("valid path rejected: %v", err)
			}
			if !tt.valid && !errors.Is(err, ErrInvalidArchive) {
				t.Errorf("error = %v, want ErrInvalidArchive", err)
			}
		})
	}
}

func TestValidateArchiveEntries(t *testing.T) {
	root := archiveEntry{name: "workspace/", kind: tar.TypeDir}
	file := archiveEntry{name: "workspace/demo.txt", kind: tar.TypeReg, content: "version-1\n"}
	tests := []struct {
		name    string
		entries []archiveEntry
		valid   bool
	}{
		{name: "empty workspace", entries: []archiveEntry{root}, valid: true},
		{name: "regular file", entries: []archiveEntry{root, file}, valid: true},
		{name: "implicit parent directory", entries: []archiveEntry{root, {name: "workspace/src/add.c", kind: tar.TypeReg, content: "int main() {}"}}, valid: true},
		{name: "explicit directory", entries: []archiveEntry{root, {name: "workspace/src/", kind: tar.TypeDir}, {name: "workspace/src/add.c", kind: tar.TypeReg}}, valid: true},
		{name: "PAX long filename", entries: []archiveEntry{root, {name: "workspace/" + strings.Repeat("a", 150), kind: tar.TypeReg, content: "data", format: tar.FormatPAX}}, valid: true},
		{name: "GNU long filename", entries: []archiveEntry{root, {name: "workspace/" + strings.Repeat("b", 150), kind: tar.TypeReg, content: "data", format: tar.FormatGNU}}, valid: true},
		{name: "missing root", entries: []archiveEntry{file}},
		{name: "root is regular file", entries: []archiveEntry{{name: "workspace", kind: tar.TypeReg}}},
		{name: "duplicate file", entries: []archiveEntry{root, file, file}},
		{name: "duplicate directory spelling", entries: []archiveEntry{root, {name: "workspace", kind: tar.TypeDir}}},
		{name: "parent file before child", entries: []archiveEntry{root, {name: "workspace/src", kind: tar.TypeReg}, {name: "workspace/src/add.c", kind: tar.TypeReg}}},
		{name: "parent file after child", entries: []archiveEntry{root, {name: "workspace/src/add.c", kind: tar.TypeReg}, {name: "workspace/src", kind: tar.TypeReg}}},
		{name: "absolute path", entries: []archiveEntry{root, {name: "/etc/passwd", kind: tar.TypeReg}}},
		{name: "traversal", entries: []archiveEntry{root, {name: "workspace/../escape", kind: tar.TypeReg}}},
		{name: "outside workspace", entries: []archiveEntry{root, {name: "other/file", kind: tar.TypeReg}}},
		{name: "symbolic link", entries: []archiveEntry{root, {name: "workspace/link", kind: tar.TypeSymlink, link: "/etc"}}},
		{name: "hard link", entries: []archiveEntry{root, file, {name: "workspace/link", kind: tar.TypeLink, link: "workspace/demo.txt"}}},
		{name: "FIFO", entries: []archiveEntry{root, {name: "workspace/pipe", kind: tar.TypeFifo}}},
		{name: "character device", entries: []archiveEntry{root, {name: "workspace/device", kind: tar.TypeChar}}},
		{name: "block device", entries: []archiveEntry{root, {name: "workspace/device", kind: tar.TypeBlock}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateArchive(makeArchive(t, tt.entries...))
			if tt.valid && err != nil {
				t.Errorf("valid archive rejected: %v", err)
			}
			if !tt.valid && !errors.Is(err, ErrInvalidArchive) {
				t.Errorf("error = %v, want ErrInvalidArchive", err)
			}
		})
	}
}

// Edit a raw tar header while preserving its checksum so validation reaches
// the intended semantic error rather than rejecting a corrupt checksum.
func changeTarHeader(block []byte, size int64, kind byte) {
	copy(block[124:136], fmt.Sprintf("%011o\x00", size))
	block[156] = kind
	copy(block[148:156], "        ")
	sum := 0
	for _, value := range block[:512] {
		sum += int(value)
	}
	copy(block[148:156], fmt.Sprintf("%06o\x00 ", sum))
}

func TestValidateArchiveIntegrity(t *testing.T) {
	root := archiveEntry{name: "workspace/", kind: tar.TypeDir}
	valid := makeArchive(t, root, archiveEntry{name: "workspace/file", kind: tar.TypeReg, content: "hello"})
	badChecksum := bytes.Clone(valid)
	badChecksum[0] ^= 1
	largeDeclaredFile := bytes.Clone(valid)
	changeTarHeader(largeDeclaredFile[512:1024], maxArchiveBytes+1, tar.TypeReg)
	directoryWithData := makeArchive(t, root)
	changeTarHeader(directoryWithData[:512], 1, tar.TypeDir)
	orphanMetadata := makeArchive(t, root, archiveEntry{name: "workspace/pax", kind: tar.TypeReg})
	changeTarHeader(orphanMetadata[512:1024], 0, tar.TypeXHeader)
	fileWithSlash := makeArchive(t, root, archiveEntry{name: "workspace/file/", kind: tar.TypeDir})
	changeTarHeader(fileWithSlash[512:1024], 0, tar.TypeReg)
	trailingData := append(bytes.Clone(valid), make([]byte, 512)...)
	trailingData[len(valid)] = 'x'
	tests := []struct {
		name  string
		data  []byte
		valid bool
	}{
		{name: "zero padding allowed", data: append(bytes.Clone(valid), make([]byte, 512)...), valid: true},
		{name: "nil archive"},
		{name: "no entries", data: makeArchive(t)},
		{name: "unaligned stream", data: valid[:len(valid)-1]},
		{name: "missing both end blocks", data: valid[:len(valid)-1024]},
		{name: "missing second end block", data: valid[:len(valid)-512]},
		{name: "truncated file", data: valid[:1024]},
		{name: "bad checksum", data: badChecksum},
		{name: "nonzero trailing data", data: trailingData},
		{name: "concatenated archives", data: append(bytes.Clone(valid), valid...)},
		{name: "expanded file size exceeds limit", data: largeDeclaredFile},
		{name: "directory declares payload", data: directoryWithData},
		{name: "orphan PAX metadata", data: orphanMetadata},
		{name: "regular file with trailing slash", data: fileWithSlash},
		{name: "oversized archive", data: make([]byte, maxArchiveBytes+512)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateArchive(tt.data)
			if tt.valid && err != nil {
				t.Errorf("valid archive rejected: %v", err)
			}
			if !tt.valid && !errors.Is(err, ErrInvalidArchive) {
				t.Errorf("error = %v, want ErrInvalidArchive", err)
			}
		})
	}
}

func TestValidateArchiveLimits(t *testing.T) {
	root := archiveEntry{name: "workspace/", kind: tar.TypeDir}
	// Two headers and two ending blocks consume 2048 bytes.
	archive := makeArchive(t, root, archiveEntry{
		name: "workspace/file", kind: tar.TypeReg,
		content: strings.Repeat("x", maxArchiveBytes-2048),
	})
	if len(archive) != maxArchiveBytes {
		t.Fatalf("test archive size = %d, want %d", len(archive), maxArchiveBytes)
	}
	if err := ValidateArchive(archive); err != nil {
		t.Errorf("exact size limit rejected: %v", err)
	}
	entries := []archiveEntry{root}
	for index := 1; index < maxArchiveEntries; index++ {
		entries = append(entries, archiveEntry{name: fmt.Sprintf("workspace/file-%d", index), kind: tar.TypeReg})
	}
	if err := ValidateArchive(makeArchive(t, entries...)); err != nil {
		t.Errorf("exact entry limit rejected: %v", err)
	}
	entries = append(entries, archiveEntry{name: "workspace/one-too-many", kind: tar.TypeReg})
	if err := ValidateArchive(makeArchive(t, entries...)); !errors.Is(err, ErrInvalidArchive) {
		t.Errorf("entry limit error = %v, want ErrInvalidArchive", err)
	}
}
