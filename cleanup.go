package main

import (
	"fmt"
	"os"
)

var decryptedFiles []string

func RegisterTempFile(path string) {
	decryptedFiles = append(decryptedFiles, path)
}

func CleanUpDecryptedFiles() {
	seen := make(map[string]bool)
	for i := len(decryptedFiles) - 1; i >= 0; i-- {
		file := decryptedFiles[i]
		if seen[file] {
			continue
		}
		seen[file] = true

		fmt.Println("Removing:", file)
		err := os.RemoveAll(file)
		if err != nil {
			fmt.Println("Failed to remove:", file, err)
		}
	}
	decryptedFiles = nil
}
