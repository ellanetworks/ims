//go:build integration && linux

package cluster

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestALockedNodeRefusesLoginsUntilItHasItsKey(t *testing.T) {
	c := newCluster(t)
	n := c.followers(c.leader())[0]
	keyPath := filepath.Join(n.dir, "encryption.key")

	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}

	n.stop()

	if err := writeSecret(keyPath); err != nil {
		t.Fatal(err)
	}

	n.start()

	eventually(t, n.name+" to be locked", func() error {
		m, err := c.member(n)
		if err != nil {
			return err
		}

		if !m.Locked {
			return errors.New("not locked")
		}

		return nil
	})

	eventually(t, n.name+" to fail the encryption check", func() error {
		_, r, err := n.readyz("")
		if err != nil {
			return err
		}

		if check, ok := r.check("encryption"); !ok || check.OK {
			return fmt.Errorf("encryption check = %+v", check)
		}

		return nil
	})

	code, _ := n.requestAs("", http.MethodPost, "/api/v1/auth/login",
		map[string]string{"email": adminEmail, "password": adminPassword}, nil)
	if code != http.StatusServiceUnavailable {
		t.Fatalf("login on a locked node = %d, want %d", code, http.StatusServiceUnavailable)
	}

	n.stop()

	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		t.Fatal(err)
	}

	n.start()

	eventually(t, n.name+" to unlock", func() error {
		m, err := c.member(n)
		if err != nil {
			return err
		}

		if m.Locked {
			return errors.New("still locked")
		}

		return nil
	})

	eventually(t, n.name+" to accept a login", func() error {
		_, err := n.login(adminEmail, adminPassword)
		return err
	})
}
