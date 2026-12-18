package main

// aig relay pair | recovery | devices | revoke: manage the phones that may use the relay
// from outside the private network.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/clitorhea/sagittarius-astar.git/internal/config"
	"github.com/clitorhea/sagittarius-astar.git/internal/remote"
)

var relayPairCmd = &cobra.Command{
	Use:   "pair",
	Short: "Show a one-time link that pairs a phone for use outside the tailnet",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		admin, err := relayAdmin()
		if err != nil {
			return err
		}
		p, err := admin.Pair(cmd.Context())
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if lines, _, err := remote.QR(p.Link); err == nil {
			for _, l := range lines {
				fmt.Fprintln(out, "  "+l)
			}
		}
		fmt.Fprintf(out, "%s\nWorks once, until %s.\n", p.Link, p.Expires.Local().Format("15:04"))
		return nil
	},
}

var relayRecoveryCmd = &cobra.Command{
	Use:   "recovery",
	Short: "Make new recovery codes, which pair a phone when you can't run 'pair'",
	Long: `Prints new recovery codes. Each pairs one phone, once, from anywhere: open the
relay's public address and enter it there. Earlier codes stop working.

Whoever has an unused code can pair their own phone, so keep them in a password
manager. 'aig relay devices' shows how many are left.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		admin, err := relayAdmin()
		if err != nil {
			return err
		}
		r, err := admin.NewRecovery(cmd.Context())
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "Recovery codes for %s\n\n", r.URL)
		for _, c := range r.Codes {
			fmt.Fprintln(out, "  "+c)
		}
		fmt.Fprintln(out, "\nSave them in a password manager: they are not shown again. Each works once.\nEarlier codes no longer work.")
		return nil
	},
}

var relayDevicesCmd = &cobra.Command{
	Use:   "devices",
	Short: "List the phones paired for use outside the tailnet",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		admin, err := relayAdmin()
		if err != nil {
			return err
		}
		list, err := admin.Devices(cmd.Context())
		if err != nil {
			return err
		}
		defer func() {
			if r, err := admin.Recovery(cmd.Context()); err == nil {
				fmt.Fprintf(cmd.OutOrStdout(), "%d recovery codes left (`aig relay recovery` makes new ones)\n", r.Left)
			}
		}()
		if len(list) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "No paired devices. `aig relay pair` adds one.")
			return nil
		}
		w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tNAME\tPAIRED\tLAST CONNECTED")
		for _, d := range list {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", d.ID, d.Name, d.Created.Local().Format("2006-01-02"), d.LastSeen.Local().Format("2006-01-02 15:04"))
		}
		return w.Flush()
	},
}

var relayRevokeCmd = &cobra.Command{
	Use:   "revoke <device id>",
	Short: "Unpair a phone and disconnect it",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		admin, err := relayAdmin()
		if err != nil {
			return err
		}
		if err := admin.Revoke(cmd.Context(), args[0]); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), "Revoked "+args[0]+".")
		return nil
	},
}

func init() {
	relayCmd.AddCommand(relayPairCmd, relayRecoveryCmd, relayDevicesCmd, relayRevokeCmd)
	for _, c := range []*cobra.Command{relayPairCmd, relayRecoveryCmd, relayDevicesCmd, relayRevokeCmd} {
		c.Flags().StringVar(&flagRelayPort, "port", "7878", "Port of a relay on this machine")
		c.SetContext(context.Background())
	}
}

// relayAdmin finds the relay to manage: the one on this machine if it has a
// token here, else the one in config.json.
func relayAdmin() (remote.Admin, error) {
	_, err := os.Stat(filepath.Join(filepath.Dir(config.Path()), "relay_token"))
	if err == nil || os.Getenv("AIG_RELAY_TOKEN") != "" {
		token, _, err := relayToken()
		if err != nil {
			return remote.Admin{}, err
		}
		return remote.Admin{Relay: "http://" + remote.ListenAddrs(flagRelayPort)[0], Token: token}, nil
	}
	rc := config.RemoteSettings(config.LoadFileConfig())
	if rc.Relay == "" || rc.Token == "" {
		return remote.Admin{}, errors.New(`no relay on this machine and no "remote" section in config.json`)
	}
	return remote.Admin{Relay: rc.Relay, Token: rc.Token}, nil
}
