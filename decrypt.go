package main

import (
	"archive/zip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/schollz/progressbar/v3"
	"github.com/spf13/cobra"
)

var (
	decryptOutputDir string
	decryptKeepFiles bool
)

var decryptCmd = &cobra.Command{
	Use:   "decrypt <encrypted-file>",
	Short: "Decrypt an archive and interactively extract files",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		session, err := RunDecryptInteractive(args[0], decryptOptions{
			OutputDir: decryptOutputDir,
			KeepFiles: decryptKeepFiles,
		})
		if err != nil {
			fmt.Printf("Decryption failed: %v\n", err)
			return
		}
		if session == nil || len(session.Paths) == 0 {
			return
		}

		fmt.Printf("\nDecrypted %d files into %s\n", len(session.Paths), session.OutputDir)
		if session.AutoCleanup {
			fmt.Println("Press Ctrl+C to clean up the extracted files and exit")
			WaitForCleanupSignal()
		}
	},
}

type decryptOptions struct {
	OutputDir string
	KeepFiles bool
}

type decryptSession struct {
	OutputDir   string
	Paths       []string
	AutoCleanup bool
}

type decryptOutputPlan struct {
	Root        string
	AutoCleanup bool
}

func init() {
	decryptCmd.Flags().StringVarP(&decryptOutputDir, "output", "o", "", "Extract files into this directory")
	decryptCmd.Flags().BoolVar(&decryptKeepFiles, "keep", false, "Keep decrypted files instead of using a temporary extraction directory")
}

func RunDecryptInteractive(encFile string, options decryptOptions) (*decryptSession, error) {
	fmt.Print("Enter decryption password: ")
	password := ReadPassword()

	// Derive key once for efficiency
	key := sha256.Sum256([]byte(password))

	// Fast index-based file listing
	fmt.Println("Reading archive index...")
	files, err := ListEncryptedFilesFromIndex(encFile)
	if err != nil {
		fmt.Printf("Failed to read index (trying fallback): %v\n", err)
		// Fallback to old method if index is missing/corrupted
		files, err = ListEncryptedFilesFallback(encFile)
		if err != nil {
			return nil, fmt.Errorf("failed to open archive: %w", err)
		}
	}

	if len(files) == 0 {
		fmt.Println("No encrypted files found in archive")
		return nil, nil
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].RelativePath < files[j].RelativePath
	})

	fmt.Printf("Found %d files in archive\n", len(files))

	selectedFiles, err := SelectFilesToDecrypt(files)
	if err != nil {
		if errors.Is(err, errSelectionCancelled) {
			fmt.Println("Decryption cancelled")
			return nil, nil
		}
		return nil, err
	}
	if len(selectedFiles) == 0 {
		fmt.Println("No files selected")
		return nil, nil
	}

	outputPlan, err := prepareDecryptOutput(encFile, options)
	if err != nil {
		return nil, err
	}
	if outputPlan.AutoCleanup {
		RegisterTempFile(outputPlan.Root)
	}

	selectedMap := make(map[string]bool)
	for _, file := range selectedFiles {
		selectedMap[file.RelativePath] = true
	}

	paths, err := DecryptSelectedFilesFromArchive(encFile, files, selectedMap, outputPlan.Root, key[:])
	if err != nil {
		if outputPlan.AutoCleanup {
			CleanUpDecryptedFiles()
		}
		return nil, err
	}
	if len(paths) == 0 {
		if outputPlan.AutoCleanup {
			CleanUpDecryptedFiles()
		}
		return nil, nil
	}

	return &decryptSession{
		OutputDir:   outputPlan.Root,
		Paths:       paths,
		AutoCleanup: outputPlan.AutoCleanup,
	}, nil
}

// Fast index-based file listing
func ListEncryptedFilesFromIndex(archivePath string) ([]FileIndexEntry, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	// Look for index file
	var indexFile *zip.File
	for _, f := range reader.File {
		if f.Name == "index.json" {
			indexFile = f
			break
		}
	}

	if indexFile == nil {
		return nil, errors.New("no index file found")
	}

	// Read index
	indexReader, err := indexFile.Open()
	if err != nil {
		return nil, err
	}
	defer indexReader.Close()

	var index ArchiveIndex
	if err := json.NewDecoder(indexReader).Decode(&index); err != nil {
		return nil, err
	}

	return index.Files, nil
}

// Fallback method for archives without index
func ListEncryptedFilesFallback(archivePath string) ([]FileIndexEntry, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	var files []FileIndexEntry
	for _, f := range reader.File {
		if strings.HasSuffix(f.Name, ".enc") {
			// Remove .enc extension for display
			originalName := strings.TrimSuffix(f.Name, ".enc")
			files = append(files, FileIndexEntry{
				ZipName:      f.Name,
				RelativePath: originalName,
				OriginalSize: int64(f.UncompressedSize64), // Approximate
			})
		}
	}

	return files, nil
}

// DecryptSelectedFilesFromArchive efficiently decrypts multiple files from an archive.
func DecryptSelectedFilesFromArchive(archivePath string, files []FileIndexEntry, selectedMap map[string]bool, outputRoot string, key []byte) ([]string, error) {
	// Open archive once
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	// Calculate total size for progress
	var totalSize int64
	var selectedFiles []FileIndexEntry
	for _, file := range files {
		if selectedMap[file.RelativePath] {
			selectedFiles = append(selectedFiles, file)
			totalSize += file.OriginalSize
		}
	}
	if len(selectedFiles) == 0 {
		return nil, nil
	}

	// Create single progress bar for all files
	bar := progressbar.DefaultBytes(totalSize, "decrypting files")

	decryptedPaths := make([]string, 0, len(selectedFiles))
	var failures []string

	// Decrypt each selected file
	for _, file := range selectedFiles {
		outputPath, err := safeOutputPath(outputRoot, file.RelativePath)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", file.RelativePath, err))
			continue
		}

		if err := decryptSingleFileFromReader(reader, file, outputPath, key, bar); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", file.RelativePath, err))
			continue
		}

		if !file.ModTime.IsZero() {
			_ = os.Chtimes(outputPath, file.ModTime, file.ModTime)
		}

		decryptedPaths = append(decryptedPaths, outputPath)
	}

	if len(failures) > 0 {
		if len(decryptedPaths) == 0 {
			return nil, fmt.Errorf("failed to decrypt selected files: %s", strings.Join(failures, "; "))
		}

		fmt.Println("\nSome files could not be decrypted:")
		for _, failure := range failures {
			fmt.Println(" -", failure)
		}
	}

	return decryptedPaths, nil
}

func DecryptFileFromArchive(archivePath string, fileInfo FileIndexEntry, outputPath, password string) error {
	// Open archive
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return err
	}
	defer reader.Close()

	// Find the file in archive
	var targetFile *zip.File
	for _, f := range reader.File {
		if f.Name == fileInfo.ZipName {
			targetFile = f
			break
		}
	}

	if targetFile == nil {
		return errors.New("file not found in archive")
	}

	// Open the encrypted file from archive
	encryptedReader, err := targetFile.Open()
	if err != nil {
		return err
	}
	defer encryptedReader.Close()

	// Create output directory if needed
	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return err
	}

	// Create output file
	outputFile, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	defer outputFile.Close()

	// Create progress bar using original file size if available
	fileSize := fileInfo.OriginalSize
	if fileSize == 0 {
		fileSize = int64(targetFile.UncompressedSize64)
	}

	bar := progressbar.DefaultBytes(
		fileSize,
		fmt.Sprintf("decrypting %s", fileInfo.RelativePath),
	)

	// Decrypt the file
	return decryptFromReader(encryptedReader, outputFile, password, bar)
}

// decryptSingleFileFromReader decrypts a single file using an already-opened archive reader
func decryptSingleFileFromReader(reader *zip.ReadCloser, fileInfo FileIndexEntry, outputPath string, key []byte, progressBar *progressbar.ProgressBar) error {
	// Find the file in archive
	var targetFile *zip.File
	for _, f := range reader.File {
		if f.Name == fileInfo.ZipName {
			targetFile = f
			break
		}
	}

	if targetFile == nil {
		return errors.New("file not found in archive")
	}

	// Open the encrypted file from archive
	encryptedReader, err := targetFile.Open()
	if err != nil {
		return err
	}
	defer encryptedReader.Close()

	// Create output directory if needed
	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return err
	}

	// Create output file
	outputFile, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	defer outputFile.Close()

	// Decrypt the file using pre-derived key
	return decryptFromReaderWithKey(encryptedReader, outputFile, key, progressBar)
}

func decryptFromReader(reader io.Reader, writer io.Writer, password string, progressBar *progressbar.ProgressBar) error {
	// Generate key from password
	key := sha256.Sum256([]byte(password))
	return decryptFromReaderWithKey(reader, writer, key[:], progressBar)
}

// decryptFromReaderWithKey decrypts using a pre-derived key for efficiency
func decryptFromReaderWithKey(reader io.Reader, writer io.Writer, key []byte, progressBar *progressbar.ProgressBar) error {
	// Create cipher
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}

	// Read IV
	iv := make([]byte, aes.BlockSize)
	if _, err := io.ReadFull(reader, iv); err != nil {
		return errors.New("failed to read IV: likely corrupted file or wrong password")
	}

	// Create cipher stream
	stream := cipher.NewCFBDecrypter(block, iv)

	// Create progress tracking reader
	progressReader := &ProgressReader{
		Reader: reader,
		Bar:    progressBar,
	}

	// Decrypt
	streamReader := &cipher.StreamReader{S: stream, R: progressReader}
	_, err = io.Copy(writer, streamReader)

	if err != nil {
		return errors.New("decryption failed: likely wrong password")
	}

	return nil
}

// Helper struct for progress tracking during decryption
type ProgressReader struct {
	Reader io.Reader
	Bar    *progressbar.ProgressBar
}

func (pr *ProgressReader) Read(p []byte) (n int, err error) {
	n, err = pr.Reader.Read(p)
	if n > 0 {
		pr.Bar.Add(n)
	}
	return
}

func prepareDecryptOutput(encFile string, options decryptOptions) (decryptOutputPlan, error) {
	if options.OutputDir != "" {
		absOutput, err := filepath.Abs(options.OutputDir)
		if err != nil {
			return decryptOutputPlan{}, err
		}
		if err := os.MkdirAll(absOutput, 0755); err != nil {
			return decryptOutputPlan{}, err
		}
		return decryptOutputPlan{Root: absOutput}, nil
	}

	if options.KeepFiles {
		cwd, err := os.Getwd()
		if err != nil {
			return decryptOutputPlan{}, err
		}

		dirName := fmt.Sprintf("%s-decrypted-%s", sanitizePathComponent(encFile), time.Now().Format("20060102-150405"))
		absOutput := filepath.Join(cwd, dirName)
		if err := os.MkdirAll(absOutput, 0755); err != nil {
			return decryptOutputPlan{}, err
		}
		return decryptOutputPlan{Root: absOutput}, nil
	}

	tempDir, err := os.MkdirTemp("", sanitizePathComponent(encFile)+"-decrypted-")
	if err != nil {
		return decryptOutputPlan{}, err
	}

	return decryptOutputPlan{
		Root:        tempDir,
		AutoCleanup: true,
	}, nil
}

func sanitizePathComponent(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if base == "" {
		return "archive"
	}

	var builder strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z':
			builder.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			builder.WriteRune(r)
		case r >= '0' && r <= '9':
			builder.WriteRune(r)
		case r == '-', r == '_':
			builder.WriteRune(r)
		default:
			builder.WriteByte('-')
		}
	}

	sanitized := strings.Trim(builder.String(), "-_")
	if sanitized == "" {
		return "archive"
	}
	return sanitized
}

func safeOutputPath(root, relativePath string) (string, error) {
	cleanRelative := filepath.Clean(filepath.FromSlash(relativePath))
	if cleanRelative == "." || cleanRelative == string(os.PathSeparator) {
		return "", errors.New("invalid output path")
	}
	if filepath.IsAbs(cleanRelative) {
		return "", errors.New("absolute paths are not allowed")
	}
	if cleanRelative == ".." || strings.HasPrefix(cleanRelative, ".."+string(os.PathSeparator)) {
		return "", errors.New("path escapes the extraction directory")
	}

	fullPath := filepath.Join(root, cleanRelative)
	relativeToRoot, err := filepath.Rel(root, fullPath)
	if err != nil {
		return "", err
	}
	if relativeToRoot == ".." || strings.HasPrefix(relativeToRoot, ".."+string(os.PathSeparator)) {
		return "", errors.New("path escapes the extraction directory")
	}

	return fullPath, nil
}

func formatFileSize(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(size)/float64(div), "KMGTPE"[exp])
}
