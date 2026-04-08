package main

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDecryptSelectedFilesFromArchiveRoundTrip(t *testing.T) {
	sourceDir := t.TempDir()
	outputArchiveDir := t.TempDir()
	extractDir := t.TempDir()

	files := map[string]string{
		"file1.txt":        "hello world",
		"nested/file2.txt": "more content",
	}

	for relativePath, content := range files {
		fullPath := filepath.Join(sourceDir, relativePath)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	archivePath := filepath.Join(outputArchiveDir, "encrypted.enc")
	key := sha256.Sum256([]byte("password"))

	if err := CreateEncryptedArchiveWithIndex(sourceDir, archivePath, key[:]); err != nil {
		t.Fatalf("CreateEncryptedArchiveWithIndex() error = %v", err)
	}

	indexEntries, err := ListEncryptedFilesFromIndex(archivePath)
	if err != nil {
		t.Fatalf("ListEncryptedFilesFromIndex() error = %v", err)
	}

	selected := map[string]bool{
		"file1.txt":        true,
		"nested/file2.txt": true,
	}

	paths, err := DecryptSelectedFilesFromArchive(archivePath, indexEntries, selected, extractDir, key[:])
	if err != nil {
		t.Fatalf("DecryptSelectedFilesFromArchive() error = %v", err)
	}

	if len(paths) != 2 {
		t.Fatalf("expected 2 decrypted files, got %d", len(paths))
	}

	for relativePath, expectedContent := range files {
		outputPath := filepath.Join(extractDir, filepath.FromSlash(relativePath))
		content, err := os.ReadFile(outputPath)
		if err != nil {
			t.Fatalf("failed to read decrypted file %s: %v", relativePath, err)
		}
		if string(content) != expectedContent {
			t.Errorf("decrypted content mismatch for %s: got %q want %q", relativePath, string(content), expectedContent)
		}
	}
}

func TestSafeOutputPathRejectsTraversal(t *testing.T) {
	root := t.TempDir()

	testCases := []string{
		"../outside.txt",
		"/absolute/path.txt",
		"..",
	}

	for _, testCase := range testCases {
		t.Run(testCase, func(t *testing.T) {
			_, err := safeOutputPath(root, testCase)
			if err == nil {
				t.Fatalf("safeOutputPath(%q) should reject unsafe paths", testCase)
			}
		})
	}
}

func TestSafeOutputPathAllowsNestedPaths(t *testing.T) {
	root := t.TempDir()

	path, err := safeOutputPath(root, "nested/example.txt")
	if err != nil {
		t.Fatalf("safeOutputPath() unexpected error = %v", err)
	}

	if !strings.HasPrefix(path, root) {
		t.Fatalf("expected output path %q to stay under %q", path, root)
	}
}

func TestDecryptSelectorCursorStaysInBounds(t *testing.T) {
	items := make([]selectableArchiveFile, 0, 50)
	for i := 0; i < 50; i++ {
		items = append(items, selectableArchiveFile{
			Entry: FileIndexEntry{
				RelativePath: filepath.ToSlash(filepath.Join("folder", "file-"+strings.Repeat("x", i%5)+".txt")),
				OriginalSize: int64(i + 1),
			},
			Label: "file",
		})
	}

	model := newDecryptSelectorModel(items)
	model.height = 10

	for i := 0; i < 200; i++ {
		model.moveCursor(1)
	}
	if model.cursor != len(model.filtered)-1 {
		t.Fatalf("expected cursor at end, got %d", model.cursor)
	}
	if model.offset < 0 || model.offset > model.cursor {
		t.Fatalf("unexpected offset after scrolling down: %d", model.offset)
	}

	for i := 0; i < 200; i++ {
		model.moveCursor(-1)
	}
	if model.cursor != 0 {
		t.Fatalf("expected cursor at start, got %d", model.cursor)
	}
	if model.offset != 0 {
		t.Fatalf("expected offset reset to 0, got %d", model.offset)
	}
}
