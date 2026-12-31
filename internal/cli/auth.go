package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/ville6000/tfs/internal/ado"
	"github.com/ville6000/tfs/internal/config"
	"github.com/ville6000/tfs/internal/keychain"
)

func (a *App) authCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Store the personal access token in the macOS Keychain",
		Long: `Store the personal access token in the macOS Keychain.

The token is stored per server (scheme://host[:port]) and only sent to that server. The
Keychain item trusts only the tfs binary that stored it, so other programs, and tfs after an
upgrade, need your approval to read it. tfs never prints the token.

The TFS_PAT environment variable, when set, takes precedence over the Keychain.`,
	}
	if a.enabled(config.Worklogs) {
		cmd.Long += `

With --7pace, the Windows user and password that 'tfs worklog' signs in to 7pace Timetracker
with are stored the same way. TFS_7PACE_USER and TFS_7PACE_PASSWORD take precedence over them.`
	}
	cmd.AddCommand(a.authLoginCmd(), a.authStatusCmd(), a.authLogoutCmd())
	return cmd
}

// authTarget returns the collection URL and origin that login and logout act on: --url, or the
// global collectionUrl. Project config and TFS_COLLECTION_URL are ignored so that a repository
// can't make you store the token for a different server.
func (a *App) authTarget(flagURL string) (string, string, error) {
	if a.secretStore() == nil {
		return "", "", fmt.Errorf("%w; set the %s environment variable instead", keychain.ErrUnsupported, config.EnvPAT)
	}
	raw := strings.TrimSpace(flagURL)
	if raw == "" {
		cfg, err := a.config()
		if err != nil {
			return "", "", err
		}
		raw = strings.TrimSpace(cfg.Global.CollectionURL)
	}
	if raw == "" {
		return "", "", errors.New("no collection URL: pass --url, or set one with `tfs config set collectionUrl <url> --global`")
	}
	if err := config.ValidateCollectionURL(raw); err != nil {
		return "", "", err
	}
	origin, err := config.Origin(raw)
	if err != nil {
		return "", "", err
	}
	if strings.HasPrefix(origin, "http://") {
		cfg, err := a.config()
		if err != nil {
			return "", "", err
		}
		if !cfg.AllowInsecure() {
			return "", "", fmt.Errorf("refusing to use the personal access token over http; use https, or set %s=1 (development only)", config.EnvAllowInsecure)
		}
	}
	return strings.TrimRight(raw, "/"), origin, nil
}

func (a *App) authLoginCmd() *cobra.Command {
	var flagURL, user string
	var noVerify, sevenPace bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Store a personal access token in the Keychain",
		Long: `Store a personal access token in the Keychain.

The token is read from standard input, or prompted for (hidden) in a terminal. It is checked
against the server before it is stored, unless --no-verify is given.`,
		Example: `  tfs auth login
  bw get notes TFS_PAT | tfs auth login
  tfs auth login --url https://ado.example.com/DefaultCollection`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if sevenPace {
				return a.sevenPaceLogin(cmd.Context(), user, noVerify)
			}
			if user != "" {
				return errors.New("--user needs --7pace")
			}
			collection, origin, err := a.authTarget(flagURL)
			if err != nil {
				return err
			}
			token, err := a.readToken(origin)
			if err != nil {
				return err
			}
			cfg, err := a.config()
			if err != nil {
				return err
			}
			client := ado.New(collection, cfg.String("apiVersion"), token)
			who := ""
			if !noVerify {
				user, err := client.CurrentUser(cmd.Context())
				if err != nil {
					return fmt.Errorf("the token was not stored: %w", err)
				}
				who = " (signed in as " + user + ")"
			}
			if err := a.secretStore()(origin, token); err != nil {
				return err
			}
			a.printf("Stored the token for %s in the Keychain%s\n", origin, who)
			if !noVerify && config.SameCollection(collection, cfg.Global.CollectionURL) {
				// The wizard could not check without a token.
				a.checkSevenPace(cmd.Context(), cfg, client)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&flagURL, "url", "", "collection URL (default: the global collectionUrl)")
	cmd.Flags().BoolVar(&noVerify, "no-verify", false, "store the token or login without checking it against the server")
	cmd.Flags().BoolVar(&sevenPace, "7pace", false, "store the Windows user and password for 7pace")
	cmd.Flags().StringVar(&user, "user", "", `Windows user for --7pace, DOMAIN\name or name@domain (default: ask)`)
	cmd.MarkFlagsMutuallyExclusive("7pace", "url")
	if a.enabled(config.Worklogs) {
		cmd.Long += `

With --7pace, store the Windows user and password for 7pace Timetracker instead, which does not
accept the token. The password is read like the token. It is tried once: repeated wrong
passwords can lock a Windows account.`
		cmd.Example += `
  tfs auth login --7pace --user 'DOMAIN\name'`
	} else {
		hideFlags(cmd, "7pace", "user")
		cmd.Flags().Lookup("no-verify").Usage = "store the token without checking it against the server"
	}
	return cmd
}

// hideFlags leaves flags out of the help and the completion of cmd; they still work.
func hideFlags(cmd *cobra.Command, names ...string) {
	for _, name := range names {
		cmd.Flags().Lookup(name).Hidden = true
	}
}

// secretStore returns what stores a secret under an account, or nil where there is no Keychain.
func (a *App) secretStore() func(account, secret string) error {
	if a.storeSecret == nil && keychain.Supported() {
		return keychain.Set
	}
	return a.storeSecret
}

// sevenPaceLogin checks and stores the Windows login for 7pace.
func (a *App) sevenPaceLogin(ctx context.Context, user string, noVerify bool) error {
	if err := a.require(config.Worklogs); err != nil {
		return err
	}
	store := a.secretStore()
	if store == nil {
		return fmt.Errorf("%w; set the %s and %s environment variables instead", keychain.ErrUnsupported, config.EnvSevenPaceUser, config.EnvSevenPacePassword)
	}
	cfg, err := a.config()
	if err != nil {
		return err
	}
	address := cfg.String("sevenPaceUrl")
	origin, account, err := cfg.SevenPaceAccount(address)
	if err != nil {
		return err
	}
	login := config.SevenPaceLogin{User: strings.TrimSpace(user)}
	if login.User == "" {
		if login.User, err = a.readUser(); err != nil {
			return err
		}
	}
	if login.Password, err = a.readSecret(fmt.Sprintf("7pace password of %s for %s", login.User, origin), "password"); err != nil {
		return err
	}
	if !noVerify {
		if _, err := ado.NewSevenPace(address, login.User, login.Password).WorklogTypes(ctx); err != nil {
			return fmt.Errorf("the login was not stored: %w", err)
		}
	}
	if err := store(account, login.Secret()); err != nil {
		return err
	}
	a.printf("Stored the 7pace login of %s for %s in the Keychain\n", login.User, origin)
	return nil
}

// readUser asks for the Windows user name in a terminal.
func (a *App) readUser() (string, error) {
	f, ok := a.stdin().(*os.File)
	if !ok || !term.IsTerminal(f.Fd()) {
		return "", errors.New(`--user is required, e.g. --user 'DOMAIN\name'`)
	}
	fmt.Fprint(a.errOut, `Windows user (DOMAIN\name): `)
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("could not read the user: %w", err)
	}
	if line = strings.TrimSpace(line); line == "" {
		return "", errors.New("no user given")
	}
	return line, nil
}

func (a *App) readToken(origin string) (string, error) {
	token, err := a.readSecret("Personal access token for "+origin, "token")
	return strings.TrimSpace(token), err
}

// readSecret reads what (such as "token") from stdin without its final line break, prompting for
// it without echo in a terminal.
func (a *App) readSecret(prompt, what string) (string, error) {
	in := a.stdin()
	var raw []byte
	var err error
	if f, ok := in.(*os.File); ok && term.IsTerminal(f.Fd()) {
		fmt.Fprintf(a.errOut, "%s: ", prompt)
		raw, err = term.ReadPassword(f.Fd())
		fmt.Fprintln(a.errOut)
	} else {
		raw, err = io.ReadAll(io.LimitReader(in, 64<<10))
	}
	if err != nil {
		return "", fmt.Errorf("could not read the %s: %w", what, err)
	}
	secret := strings.TrimRight(string(raw), "\r\n")
	if strings.TrimSpace(secret) == "" {
		return "", fmt.Errorf("no %s given", what)
	}
	return secret, nil
}

func (a *App) authStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show where the token for the current collection comes from",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := a.config()
			if err != nil {
				return err
			}
			raw := cfg.String("collectionUrl")
			if raw == "" {
				return errors.New("no collection URL configured; run `tfs config wizard`")
			}
			origin, err := config.Origin(raw)
			if err != nil {
				return err
			}
			a.printf("server: %s\n", origin)
			a.printf("token:  %s\n", tokenSource(origin))
			if !cfg.Enabled(config.Worklogs) {
				return nil
			}
			address := cfg.String("sevenPaceUrl")
			_, account, err := cfg.SevenPaceAccount(address)
			if err != nil {
				return err
			}
			a.printf("7pace:  %s\n", address)
			a.printf("login:  %s\n", secretSource(account, config.EnvSevenPaceUser, "tfs auth login --7pace"))
			return nil
		},
	}
}

// tokenSource describes where the token for origin comes from, without reading it.
func tokenSource(origin string) string { return secretSource(origin, config.EnvPAT, "tfs auth login") }

// secretSource describes whether a secret comes from the environment variable env or from the
// Keychain item of account, without reading it. login is the command that stores it.
func secretSource(account, env, login string) string {
	if os.Getenv(env) != "" {
		return env + " environment variable"
	}
	ok, err := keychain.Exists(account)
	switch {
	case errors.Is(err, keychain.ErrUnsupported):
		return "not set (set " + env + ")"
	case err != nil:
		return "unknown (" + err.Error() + ")"
	case ok:
		return "Keychain"
	}
	return "not set (run `" + login + "`)"
}

func (a *App) authLogoutCmd() *cobra.Command {
	var flagURL string
	var sevenPace bool
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Remove the stored token from the Keychain",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var origin, account string
			var err error
			what := "token"
			if sevenPace {
				what = "7pace login"
				var cfg *config.Config
				if cfg, err = a.config(); err != nil {
					return err
				}
				address := cfg.String("sevenPaceUrl")
				if address == "" || address == config.NoSevenPace {
					return errors.New("no 7pace address configured, so there is no login to remove")
				}
				// The worklogs that were read with the login go with it.
				if err := removeWorklogCache(address); err != nil {
					return err
				}
				origin, account, err = cfg.SevenPaceAccount(address)
			} else {
				_, origin, err = a.authTarget(flagURL)
				account = origin
			}
			if err != nil {
				return err
			}
			if err := keychain.Delete(account); err != nil {
				if errors.Is(err, keychain.ErrNotFound) {
					a.printf("No %s stored for %s\n", what, origin)
					return nil
				}
				return err
			}
			a.printf("Removed the %s for %s from the Keychain\n", what, origin)
			return nil
		},
	}
	cmd.Flags().StringVar(&flagURL, "url", "", "collection URL (default: the global collectionUrl)")
	cmd.Flags().BoolVar(&sevenPace, "7pace", false, "remove the Windows login for 7pace, and the cached worklogs, instead")
	cmd.MarkFlagsMutuallyExclusive("7pace", "url")
	if !a.enabled(config.Worklogs) {
		hideFlags(cmd, "7pace")
	}
	return cmd
}
