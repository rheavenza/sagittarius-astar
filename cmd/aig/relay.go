package main

// aig relay: the server between aig sessions and the phone (see
// internal/remote). Run it on an always-on machine of the tailnet.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/clitorhea/sagittarius-astar.git/internal/config"
	"github.com/clitorhea/sagittarius-astar.git/internal/remote"
)

var (
	flagRelayListen    []string
	flagRelayPort      string
	flagRelayShowToken bool
)

var relayCmd = &cobra.Command{
	Use:   "relay",
	Short: "Run the remote-control relay (phone page + session forwarding)",
	Long: `Runs the relay that mirrors aig sessions to a phone.

By default it listens on this machine's Tailscale addresses only (or on
127.0.0.1 when tailscaled runs in userspace-networking mode, which forwards
tailnet connections there), never on the LAN.

The token is read from $AIG_RELAY_TOKEN, else from relay_token next to
config.json (created on first run). aig sessions need the same token in
config.json: "remote": {"relay": "http://<this host>:7878", "token": "…"}.`,
	Args: cobra.NoArgs,
	RunE: runRelay,
}

func init() {
	rootCmd.AddCommand(relayCmd)
	relayCmd.Flags().StringSliceVar(&flagRelayListen, "listen", nil, "Address(es) to listen on, e.g. 100.89.143.50:7878 (default: Tailscale addresses, else 127.0.0.1)")
	relayCmd.Flags().StringVar(&flagRelayPort, "port", "7878", "Port for the default addresses")
	relayCmd.Flags().BoolVar(&flagRelayShowToken, "show-token", false, "Print the token and exit")
}

// relayToken returns the relay token and where it came from, creating the
// token file on first use.
func relayToken() (token, source string, err error) {
	if t := strings.TrimSpace(os.Getenv("AIG_RELAY_TOKEN")); t != "" {
		return t, "$AIG_RELAY_TOKEN", nil
	}
	path := filepath.Join(filepath.Dir(config.Path()), "relay_token")
	if b, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(b)); t != "" {
			return t, path, nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", "", err
	}
	t := remote.NewToken()
	if err := os.WriteFile(path, []byte(t+"\n"), 0o600); err != nil {
		return "", "", err
	}
	return t, path + " (new)", nil
}

func runRelay(cmd *cobra.Command, _ []string) error {
	token, source, err := relayToken()
	if err != nil {
		return fmt.Errorf("relay token: %w", err)
	}
	if flagRelayShowToken {
		fmt.Fprintln(cmd.OutOrStdout(), token)
		return nil
	}
	addrs := flagRelayListen
	if len(addrs) == 0 {
		addrs = remote.ListenAddrs(flagRelayPort)
	}

	logf := func(format string, args ...any) {
		fmt.Fprintf(os.Stderr, "%s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
	}
	relay := remote.NewRelay(token, logf)
	srv := &http.Server{Handler: relay.Handler(), ReadHeaderTimeout: 10 * time.Second}

	errc := make(chan error, len(addrs))
	for _, a := range addrs {
		ln, err := net.Listen("tcp", a)
		if err != nil {
			return fmt.Errorf("listen %s: %w", a, err)
		}
		logf("relay: listening on http://%s", ln.Addr())
		go func() { errc <- srv.Serve(ln) }()
	}
	logf("relay: token from %s (aig relay --show-token prints it)", source)
	if len(flagRelayListen) == 0 && strings.HasPrefix(addrs[0], "127.0.0.1:") {
		logf("relay: no Tailscale interface found; listening on loopback (reachable over the tailnet only with userspace-networking tailscaled)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-ctx.Done():
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}
