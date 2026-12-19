package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/paul/minecraftctl/pkg/maps"
	"github.com/spf13/cobra"
)

func init() {
	cmd := &cobra.Command{
		Use:   "publish-plan <output-directory>",
		Short: "Print a JSON upload plan for a completed map directory without publishing",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var previous maps.PublishPlan
			if cmd.Flags().Changed("previous") {
				path, _ := cmd.Flags().GetString("previous")
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				if err := json.Unmarshal(data, &previous); err != nil {
					return fmt.Errorf("read previous plan: %w", err)
				}
				if previous.SHA256 == nil {
					return fmt.Errorf("previous plan lacks sha256 inventory")
				}
			}
			plan, err := maps.PlanPublication(args[0], previous.SHA256)
			if err != nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(plan)
		},
	}
	cmd.Flags().String("previous", "", "JSON plan from the last successful publication of this directory")
	MapCmd.AddCommand(cmd)
}
