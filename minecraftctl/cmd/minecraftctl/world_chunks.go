package main

import (
	"encoding/json"
	"fmt"
	"io"
	"text/tabwriter"

	"github.com/paul/minecraftctl/pkg/chunks"
	"github.com/paul/minecraftctl/pkg/worlds"
	"github.com/spf13/cobra"
)

var (
	chunksDimension string
	chunksJSON      bool
)

// chunksReport is the --json output of `world chunks`.
type chunksReport struct {
	World      string                   `json:"world"`
	SaveDir    string                   `json:"save_dir"`
	Dimensions []*chunks.DimensionStats `json:"dimensions"`
}

var worldChunksCmd = &cobra.Command{
	Use:   "chunks <world>",
	Short: "Report chunk counts and sizes by play time (InhabitedTime)",
	Long: `Scan a world's region files and bucket its chunks by InhabitedTime, the
total time players have spent near each chunk. Read-only; safe to run while the
world is running (chunks being written may show up as unreadable).

Use it to judge how much space pruning rarely visited chunks would save.`,
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: worldCompletionFunc,
	RunE: func(cmd *cobra.Command, args []string) error {
		dims := chunks.Dimensions
		if chunksDimension != "" {
			if !chunks.KnownDimension(chunksDimension) {
				return fmt.Errorf("unknown dimension %q (want overworld, nether or end)", chunksDimension)
			}
			dims = []string{chunksDimension}
		}

		saveDir, err := worlds.SaveDir(args[0])
		if err != nil {
			return err
		}

		report := chunksReport{World: args[0], SaveDir: saveDir}
		for _, dim := range dims {
			s, err := chunks.ScanDimension(saveDir, dim, chunks.DefaultBuckets)
			if err != nil {
				return err
			}
			report.Dimensions = append(report.Dimensions, s)
		}

		out := cmd.OutOrStdout()
		if chunksJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(report)
		}
		printChunksReport(out, report)
		return nil
	},
}

func printChunksReport(out io.Writer, report chunksReport) {
	for i, s := range report.Dimensions {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintf(out, "%s (%s)\n", s.Dimension, s.RegionDir)
		if !s.Found {
			fmt.Fprintln(out, "  no region data")
			continue
		}
		fmt.Fprintf(out, "  Regions: %d  Chunks: %d  Size: %s\n", s.Regions, s.Chunks, formatSize(s.SizeBytes))
		if s.External > 0 {
			fmt.Fprintf(out, "  Oversized chunks (.mcc): %d\n", s.External)
		}
		if s.Unreadable > 0 || s.UnreadableRegions > 0 {
			fmt.Fprintf(out, "  Unreadable: %d chunks (%s), %d region files\n",
				s.Unreadable, formatSize(s.UnreadableBytes), s.UnreadableRegions)
		}
		if s.Chunks == 0 {
			continue
		}

		w := tabwriter.NewWriter(out, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintln(w, "  INHABITED\tCHUNKS\t%\tSIZE\t")
		for _, b := range s.Buckets {
			fmt.Fprintf(w, "  %s\t%d\t%.1f%%\t%s\t\n", b.Label, b.Chunks, b.Percent, formatSize(b.SizeBytes))
		}
		w.Flush()
	}
}

func init() {
	WorldCmd.AddCommand(worldChunksCmd)
	worldChunksCmd.Flags().StringVar(&chunksDimension, "dimension", "", "Only scan one dimension (overworld, nether, end)")
	worldChunksCmd.Flags().BoolVar(&chunksJSON, "json", false, "Output JSON")
	worldChunksCmd.RegisterFlagCompletionFunc("dimension", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return chunks.Dimensions, cobra.ShellCompDirectiveNoFileComp
	})
}
