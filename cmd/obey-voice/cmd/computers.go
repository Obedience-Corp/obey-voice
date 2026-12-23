//go:build !integration

package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/Obedience-Corp/obey-voice/internal/connect"
	"github.com/Obedience-Corp/obey-voice/pkg/voiceagent/config"
)

func init() { rootCmd.AddCommand(newComputersCmd()) }

// OtherComputers are the computers this one is paired with, for the desktop
// app.
func OtherComputers() *connect.Computers { return connect.New(config.ConfigDir()) }

func newComputersCmd() *cobra.Command {
	var asJSON bool
	list := func(cmd *cobra.Command, _ []string) error {
		known, err := OtherComputers().List()
		if err != nil {
			return err
		}
		if asJSON {
			return writeJSON(cmd, known)
		}
		if len(known) == 0 {
			fmt.Fprintf(cmd.OutOrStdout(), "This computer is not paired with another. Run `%s host` on the other one and copy the command it prints.\n", config.CurrentProduct().Command)
		}
		for _, c := range known {
			fmt.Fprintf(cmd.OutOrStdout(), "%s  %s\n", c.Name, c.Address)
		}
		return nil
	}
	cmd := &cobra.Command{
		Use:   "computers",
		Short: "The other computers you can use Obey Voice on",
		Long: `The computers this one is paired with. "obey-voice connect <computer>" opens
Obey Voice on one.`,
		Args: cobra.NoArgs, RunE: list,
	}
	cmd.PersistentFlags().BoolVar(&asJSON, "json", false, "Print it as JSON, for a program")
	cmd.AddCommand(&cobra.Command{Use: "list", Short: "The computers this one is paired with", Args: cobra.NoArgs, RunE: list})

	var device string
	pair := &cobra.Command{
		Use: "pair ADDRESS CODE", Short: "Pair with a computer, without opening a window on it", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			computers := OtherComputers()
			to, err := computers.Pair(cmd.Context(), args[0], args[1], cmp.Or(device, computers.DeviceName()))
			if err != nil {
				return err
			}
			if asJSON {
				return writeJSON(cmd, to)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Paired with %s. It still has to allow this device.\n", to.Name)
			return nil
		},
	}
	pair.Flags().StringVar(&device, "name", "", "What to call this device there (default: this computer's name)")
	cmd.AddCommand(pair,
		&cobra.Command{
			Use: "show COMPUTER", Short: "What it has open and saved, or why it cannot be used", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				computers := OtherComputers()
				to, err := computers.Find(args[0])
				if err != nil {
					return err
				}
				there, err := computers.Look(cmd.Context(), to.ID)
				if asJSON {
					if why, ok := errors.AsType[*connect.Error](err); ok {
						return writeJSON(cmd, map[string]any{"computer": to, "problem": why})
					}
				}
				if err != nil {
					return withCommand(err, config.CurrentProduct().Command)
				}
				if asJSON {
					return writeJSON(cmd, there)
				}
				out := cmd.OutOrStdout()
				for _, c := range there.Open {
					how := "open in a window"
					if c.Links == 0 {
						how = "left open, and waiting for you"
					}
					fmt.Fprintf(out, "A conversation %s, begun %s\n", how, ago(time.Since(c.Started)))
				}
				for _, c := range there.Saved {
					fmt.Fprintf(out, "%s  %s  %s\n", c.ID, ago(time.Since(c.Updated)), c.Title)
				}
				return nil
			},
		},
		&cobra.Command{
			Use: "forget COMPUTER", Short: "Forget a computer. Using it again takes a new code", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				computers := OtherComputers()
				to, err := computers.Find(args[0])
				if err != nil {
					return err
				}
				if err := computers.Forget(to.ID); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s is forgotten. It still lists this device until you remove it there.\n", to.Name)
				return nil
			},
		})
	return cmd
}
