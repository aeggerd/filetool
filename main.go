package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "filetool",
	Short: "File backup and encryption tool",
}

func main() {
	rootCmd.AddCommand(backupCmd)
	rootCmd.AddCommand(encryptCmd)
	rootCmd.AddCommand(decryptCmd)
	rootCmd.AddCommand(completionCmd)
	rootCmd.Execute()
}

func WaitForCleanupSignal() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	<-ctx.Done()
	fmt.Println("\nCleaning up decrypted files...")
	CleanUpDecryptedFiles()
}
