package main

// aig key: keep API keys in the OS keychain (internal/secrets) instead of
// plain text in config.json.

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/clitorhea/sagittarius-astar.git/internal/config"
	"github.com/clitorhea/sagittarius-astar.git/internal/secrets"
)

var keyCmd = &cobra.Command{
	Use:   "key",
	Short: "Keep API keys in the OS keychain instead of config.json",
	Long: `Stores API keys in the operating system's secure store: Windows Credential
Manager, the macOS Keychain, or the Secret Service on Linux (GNOME Keyring,
KWallet). No admin rights are needed; entries belong to your user.

config.json then holds only a reference, e.g. "nvidia_api_key": "keyring:nim".
Environment variables (GEMINI_API_KEY, DEEPSEEK_API_KEY, NVIDIA_API_KEY,
AIG_SUBAGENT_API_KEY) still work and take precedence. Plain-text keys in
config.json keep working too; ` + "`aig key migrate`" + ` moves them.

Names: gemini, deepseek, nim (or nvidia), subagent. Any other name stores a
key you can reference yourself as "keyring:<name>".

Set AIG_NO_KEYRING=1 to never use the keychain (e.g. headless Linux without
a Secret Service).`,
	Example: `  aig key set nim              # prompts for the key (input hidden)
  echo $KEY | aig key set subagent
  aig key list
  aig key migrate              # move plain-text keys out of config.json
  aig key delete deepseek`,
}

var keySetCmd = &cobra.Command{
	Use:   "set <name>",
	Short: "Save a key in the keychain (read from the terminal, hidden, or from stdin)",
	Args:  cobra.ExactArgs(1),
	RunE:  runKeySet,
}

var keyListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls", "status"},
	Short:   "Show where each API key comes from (never prints the keys)",
	Args:    cobra.NoArgs,
	RunE:    runKeyList,
}

var keyDeleteCmd = &cobra.Command{
	Use:     "delete <name>",
	Aliases: []string{"rm", "remove"},
	Short:   "Remove a key from the keychain (and its reference from config.json)",
	Args:    cobra.ExactArgs(1),
	RunE:    runKeyDelete,
}

var keyMigrateCmd = &cobra.Command{
	Use:   "migrate",
	Short: "Move every plain-text key in config.json into the keychain",
	Args:  cobra.NoArgs,
	RunE:  runKeyMigrate,
}

func init() {
	rootCmd.AddCommand(keyCmd)
	keyCmd.AddCommand(keySetCmd, keyListCmd, keyDeleteCmd, keyMigrateCmd)
}

// readKey reads the key: hidden from the terminal, else the first line of
// stdin.
func readKey(cmd *cobra.Command, name string) (string, error) {
	fd := int(os.Stdin.Fd())
	if term.IsTerminal(fd) {
		fmt.Fprintf(cmd.ErrOrStderr(), "Paste the %s API key (input hidden), then Enter: ", name)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(cmd.ErrOrStderr())
		if err != nil {
			return "", err
		}
		return string(b), nil
	}
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return line, nil
}

func runKeySet(cmd *cobra.Command, args []string) error {
	name := strings.ToLower(strings.TrimSpace(args[0]))
	slot, known := config.LookupKeySlot(name)
	if known {
		name = slot.Name
	} else if !secrets.ValidName(name) {
		return fmt.Errorf("invalid name %q: use gemini, deepseek, nim, subagent, or lower-case letters, digits, '.', '_', '-'", name)
	}
	value, err := readKey(cmd, name)
	if err != nil {
		return err
	}
	slot, known, err = config.SaveKey(name, value)
	if err != nil {
		if errors.Is(err, secrets.ErrUnavailable) {
			return fmt.Errorf("%w\nThe keychain can't be used here. Set the key in an environment variable instead%s, or put it in %s", err, envHint(slot, known), config.Path())
		}
		return err
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Saved the %s key in %s.\n", name, secrets.Backend())
	if known {
		fmt.Fprintf(out, "%s: %q now has %q.\n", config.Path(), slot.Field(), config.KeyRef(name))
		if os.Getenv(slot.Env) != "" {
			fmt.Fprintf(out, "Note: $%s is set and takes precedence over the keychain.\n", slot.Env)
		}
	} else {
		fmt.Fprintf(out, "Reference it in config.json as %q.\n", config.KeyRef(name))
	}
	return nil
}

func envHint(slot config.KeySlot, known bool) string {
	if !known {
		return ""
	}
	return " (" + slot.Env + ")"
}

func runKeyList(cmd *cobra.Command, _ []string) error {
	fc, err := config.LoadFileConfigE()
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tKEY\tSOURCE")
	plain := false
	for _, s := range config.KeySlots() {
		r := config.ResolveKey(s, fc)
		fmt.Fprintf(tw, "%s\t%s\t%s\n", s.Name, mask(r.Value), r.Describe(s))
		if s.ConfigValue(fc) != "" {
			if _, isRef := config.ParseKeyRef(s.ConfigValue(fc)); !isRef {
				plain = true
			}
		}
	}
	_ = tw.Flush()
	fmt.Fprintf(out, "\nKeychain: %s, %s.\n", secrets.Backend(), keychainStatus())
	if plain {
		fmt.Fprintln(out, "config.json has plain-text keys: `aig key migrate` moves them into the keychain.")
	}
	return nil
}

// keychainStatus probes the store with a lookup of an entry that never
// exists.
func keychainStatus() string {
	_, err := secrets.Get("aig-probe")
	switch {
	case err == nil, errors.Is(err, secrets.ErrNotFound):
		return "available"
	default:
		return err.Error()
	}
}

// mask shows only the last 4 characters of a key, to tell keys apart.
func mask(v string) string {
	switch {
	case v == "":
		return "-"
	case len(v) < 12:
		return "****"
	default:
		return "…" + v[len(v)-4:]
	}
}

func runKeyDelete(cmd *cobra.Command, args []string) error {
	name := strings.ToLower(strings.TrimSpace(args[0]))
	if s, ok := config.LookupKeySlot(name); ok {
		name = s.Name
	}
	removed, err := config.DeleteKey(name)
	if err != nil {
		return err
	}
	if removed {
		fmt.Fprintf(cmd.OutOrStdout(), "Removed the %s key from %s.\n", name, secrets.Backend())
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "%s has no %s key.\n", secrets.Backend(), name)
	}
	return nil
}

func runKeyMigrate(cmd *cobra.Command, _ []string) error {
	done, err := config.MigrateKeys()
	out := cmd.OutOrStdout()
	for _, m := range done {
		if m.Err == nil {
			fmt.Fprintf(out, "Moved %s (%s) to %s.\n", m.Slot.Name, m.Slot.Field(), config.KeyRef(m.Slot.Name))
		}
	}
	if err != nil {
		return fmt.Errorf("migration stopped, config.json still has the remaining keys: %w", err)
	}
	if len(done) == 0 {
		fmt.Fprintln(out, "No plain-text keys in config.json.")
		return nil
	}
	fmt.Fprintf(out, "Done: config.json now holds only references; the keys are in %s.\n", secrets.Backend())
	return nil
}
