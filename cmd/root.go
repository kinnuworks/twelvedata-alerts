// Package cmd holds the engine's run modes as cobra commands.
package cmd

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

var root = &cobra.Command{
	Use:   "tripwire",
	Short: "Alert engine on Twelve Data: each firing stored and served exactly once",
}

// Execute runs the command line.
func Execute() {
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
