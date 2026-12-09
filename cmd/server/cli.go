package main

import (
	"crypto/rand"
	"encoding/base32"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/user"
	"github.com/abdafwann/peace-parrot/pkg/config"
	dbpkg "github.com/abdafwann/peace-parrot/pkg/database"
	"golang.org/x/crypto/bcrypt"
)

const cliUsage = `Usage:
  server                          run the server
  server reset-password <user>    set a new random password for <user> and
                                  sign them out everywhere

In Docker: docker compose exec app /app/server reset-password <user>
`

// runCLI runs an administrative command and returns the exit code.
func runCLI(args []string, out, errOut io.Writer) int {
	switch {
	case len(args) == 2 && args[0] == "reset-password":
		cfg := config.Load()
		// Never create a database here: a wrong working directory or DB_PATH
		// should fail loudly, not reset a password in an empty new file.
		if _, err := os.Stat(cfg.Database.Path); err != nil {
			fmt.Fprintf(errOut, "database not found at %s (set DB_PATH or run from the server directory): %v\n", cfg.Database.Path, err)
			return 1
		}
		db, err := dbpkg.New(cfg.Database.Path)
		if err != nil {
			fmt.Fprintf(errOut, "open database: %v\n", err)
			return 1
		}
		defer db.Close()
		sessions := auth.NewSessionManager(db, time.Duration(cfg.Session.TTLDays)*24*time.Hour)
		password, err := resetPassword(user.NewStore(db), sessions, args[1])
		if err != nil {
			fmt.Fprintf(errOut, "reset-password: %v\n", err)
			return 1
		}
		fmt.Fprintf(out, "New password for %s: %s\nAll of their sessions were ended. Ask them to change it after logging in.\n", strings.ToLower(args[1]), password)
		return 0
	case len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help"):
		fmt.Fprint(out, cliUsage)
		return 0
	default:
		fmt.Fprint(errOut, cliUsage)
		return 2
	}
}

// resetPassword gives the user a new random password and ends all of their
// sessions. Open WebSockets notice within their session recheck interval.
func resetPassword(users *user.Store, sessions *auth.SessionManager, username string) (string, error) {
	u, err := users.GetUserByUsername(strings.ToLower(strings.TrimSpace(username)))
	if err != nil || u == nil {
		return "", fmt.Errorf("no user named %q", username)
	}
	password, err := randomPassword()
	if err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
	if err != nil {
		return "", err
	}
	if err := users.UpdatePassword(u.ID, string(hash)); err != nil {
		return "", err
	}
	if err := sessions.RevokeUser(u.ID); err != nil {
		return "", fmt.Errorf("password changed, but sessions were not ended: %w", err)
	}
	return password, nil
}

// randomPassword returns a password that satisfies auth.ValidatePassword.
func randomPassword() (string, error) {
	for {
		raw := make([]byte, 15)
		if _, err := rand.Read(raw); err != nil {
			return "", err
		}
		s := strings.ToLower(base32.StdEncoding.EncodeToString(raw)) // 24 chars
		password := s[0:6] + "-" + s[6:12] + "-" + s[12:18] + "-" + s[18:24]
		if auth.ValidatePassword(password) == nil {
			return password, nil
		}
	}
}
