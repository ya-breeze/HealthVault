package server

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractHCDBBounds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		size     int
		fakeSize bool
		wantErr  bool
	}{
		{name: "exact limit", size: 8},
		{name: "oversized expanded entry", size: 9, wantErr: true},
		{name: "forged small header", size: 64, fakeSize: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var archive bytes.Buffer
			writer := zip.NewWriter(&archive)
			entry, err := writer.Create("health_connect_export.db")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := entry.Write(bytes.Repeat([]byte("x"), tc.size)); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			data := archive.Bytes()
			if tc.fakeSize {
				// ZIP central directory's declared uncompressed size can lie.
				offset := bytes.Index(data, []byte{'P', 'K', 1, 2})
				if offset < 0 {
					t.Fatal("missing central directory")
				}
				binary.LittleEndian.PutUint32(data[offset+24:offset+28], 8)
			}
			archivePath := filepath.Join(t.TempDir(), "upload.zip")
			if err := os.WriteFile(archivePath, data, 0o600); err != nil {
				t.Fatal(err)
			}
			outputDir := t.TempDir()
			t.Setenv("TMPDIR", outputDir)
			path, cleanup, err := extractHCDBLimit(archivePath, 8)
			if (err != nil) != tc.wantErr {
				t.Fatalf("error = %v, want error %v", err, tc.wantErr)
			}
			if err == nil {
				body, err := os.ReadFile(path)
				if err != nil || len(body) != tc.size {
					t.Fatalf("extracted %d bytes, error %v", len(body), err)
				}
				cleanup()
			}
			leftovers, err := os.ReadDir(outputDir)
			if err != nil || len(leftovers) != 0 {
				t.Fatalf("extraction left files: %v, error %v", leftovers, err)
			}
		})
	}
}
