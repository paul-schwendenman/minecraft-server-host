package main

import (
	"fmt"
	"path/filepath"

	"github.com/paul/minecraftctl/pkg/config"
	"github.com/paul/minecraftctl/pkg/maps"
	"github.com/spf13/cobra"
)

func init() {
	MapCmd.AddCommand(&cobra.Command{
		Use:               "input-hash <world>",
		Short:             "Hash map config, region files and stable level metadata for a restored world",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: worldCompletionFunc,
		RunE: func(cmd *cobra.Command, args []string) error {
			if !filepath.IsLocal(args[0]) || filepath.Base(args[0]) != args[0] || args[0] == "." {
				return fmt.Errorf("expected one world name")
			}
			digest, err := maps.InputHash(filepath.Join(config.Get().WorldsDir, args[0]))
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), digest)
			return nil
		},
	})
}
