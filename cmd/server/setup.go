package main

import (
	"crypto/rand"
	"encoding/base32"
	"log"

	"github.com/abdafwann/peace-parrot/internal/auth"
	"github.com/abdafwann/peace-parrot/internal/invite"
	"github.com/abdafwann/peace-parrot/internal/user"
)

// configureSetupToken guards creation of the first (admin) account. While no
// account exists, registering requires the setup token: the configured one,
// or a random one printed to the log, so nobody else can claim a new server.
func configureSetupToken(authHandler *auth.AuthHandler, invites *invite.Handler, users *user.Store, configured string) error {
	n, err := users.CountUsers()
	if err != nil {
		return err
	}
	token := configured
	if n == 0 {
		log.Printf("============================================================")
		if token == "" {
			if token, err = generateSetupToken(); err != nil {
				return err
			}
			log.Printf(" No accounts yet. Register the admin account using this")
			log.Printf(" code in the Invite Code field: %s", token)
			log.Printf(" (A new code is generated on every restart until then.)")
		} else {
			// Never echo a configured secret into the log.
			log.Printf(" No accounts yet. Register the admin account using the")
			log.Printf(" ADMIN_SETUP_TOKEN value in the Invite Code field.")
		}
		log.Printf("============================================================")
	}
	authHandler.SetSetupToken(token)
	invites.SetSetupCheck(authHandler.SetupCodeValid)
	return nil
}

func generateSetupToken() (string, error) {
	raw := make([]byte, 15)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "SETUP-" + base32.StdEncoding.EncodeToString(raw), nil
}
