package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/encryption"
)

func rotateInMemory(t *testing.T, d *DB) {
	t.Helper()

	_, next, _, err := d.keys.Rotate(testClusterKey(t))
	if err != nil {
		t.Fatal(err)
	}

	d.keys.Install(next)
}

func TestAWriteUnderAnUnknownDataKeyIsRetried(t *testing.T) {
	d := openTestDB(t)
	rotateInMemory(t, d)

	o, err := d.GetOIDC(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	o.ClientSecret = "the client secret"

	err = d.UpdateOIDC(context.Background(), o)
	if !errors.Is(err, ErrStaleDataKey) || !errors.Is(err, ErrBusy) {
		t.Fatalf("a client secret under a term the cluster does not use = %v, want a busy %v", err, ErrStaleDataKey)
	}

	if v := rawColumn(t, d, "oidc", "client_secret"); v != nil {
		t.Fatalf("the client secret is stored: %x", v)
	}
}

func TestRotationMovesValuesToTheActiveTerm(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	o, err := d.GetOIDC(ctx)
	if err != nil {
		t.Fatal(err)
	}

	o.ClientSecret = "the client secret"

	if err := d.UpdateOIDC(ctx, o); err != nil {
		t.Fatal(err)
	}

	st, err := d.EncryptionKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}

	sealed, next, upgrade, err := d.keys.Rotate(testClusterKey(t))
	if err != nil {
		t.Fatal(err)
	}

	change, err := d.PrepareKeyChange(ctx, st, false, sealed, next, upgrade)
	if err != nil {
		t.Fatal(err)
	}

	if err := d.ChangeKeys(ctx, change); err != nil {
		t.Fatal(err)
	}

	d.keys.Install(next)

	if st, err := d.EncryptionKeys(ctx); err != nil || len(st.Upgrades) != 1 {
		t.Fatalf("upgrade entries after a rotation = %d, %v; want 1", len(st.Upgrades), err)
	}

	if err := d.ForgetUpgrades(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	if st, err := d.EncryptionKeys(ctx); err != nil || len(st.Upgrades) != 0 {
		t.Fatalf("upgrade entries after the grace period = %d, %v; want none", len(st.Upgrades), err)
	}

	if err := d.ChangeKeys(ctx, change); !errors.Is(err, ErrKeysChanged) {
		t.Fatalf("the same change twice = %v, want %v", err, ErrKeysChanged)
	}

	if got, err := d.GetOIDC(ctx); err != nil || got.ClientSecret != o.ClientSecret {
		t.Fatalf("the re-encrypted client secret = %q, %v", got.ClientSecret, err)
	}

	st, err = d.EncryptionKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}

	unused, err := d.UnusedTerms(ctx, st)
	if err != nil || len(unused) != 1 || unused[0] != 1 {
		t.Fatalf("unused terms = %v, %v; want [1]", unused, err)
	}
}

func TestUndecryptableSecretsDoNotBlockRotation(t *testing.T) {
	ctx := context.Background()
	d := openTestDB(t)

	o, err := d.GetOIDC(ctx)
	if err != nil {
		t.Fatal(err)
	}

	o.ClientSecret = "the client secret"

	if err := d.UpdateOIDC(ctx, o); err != nil {
		t.Fatal(err)
	}

	before, err := d.Secrets(ctx)
	if err != nil {
		t.Fatal(err)
	}

	conn, err := sql.Open("sqlite3", "file:"+d.path)
	if err != nil {
		t.Fatal(err)
	}

	for _, q := range []string{
		`UPDATE jwt_secret SET secret = zeroblob(length(secret))`,
		`UPDATE oidc SET client_secret = zeroblob(length(client_secret))`,
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}

	_ = conn.Close()

	if got, err := d.GetOIDC(ctx); err != nil || got.ClientSecret != "" || got.ClientSecretLocked {
		t.Fatalf("GetOIDC with an undecryptable client secret = %q locked=%v, %v", got.ClientSecret,
			got.ClientSecretLocked, err)
	}

	st, err := d.EncryptionKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}

	sealed, next, upgrade, err := d.keys.Rotate(testClusterKey(t))
	if err != nil {
		t.Fatal(err)
	}

	change, err := d.PrepareKeyChange(ctx, st, false, sealed, next, upgrade)
	if err != nil {
		t.Fatal(err)
	}

	if err := d.ChangeKeys(ctx, change); err != nil {
		t.Fatal(err)
	}

	d.keys.Install(next)

	after, err := d.Secrets(ctx)
	if err != nil || len(after.JWT) != jwtSecretLength || bytes.Equal(after.JWT, before.JWT) ||
		!bytes.Equal(after.OIDCCookieKey, before.OIDCCookieKey) {
		t.Fatalf("secrets after the rotation = %+v, %v; want a new JWT secret only", after, err)
	}

	if v := rawColumn(t, d, "oidc", "client_secret"); v != nil {
		t.Fatalf("the undecryptable client secret is still %x, want NULL", v)
	}
}

const (
	retireMemberA = "01a1ac75-e354-762b-b38f-013c0a7ca8a1"
	retireMemberB = "01a1ac75-e354-762b-b38f-013c0a7ca8b2"
)

func registerKey(t *testing.T, d *DB, id, address, key string) {
	t.Helper()

	if err := d.RegisterMember(context.Background(), Member{
		NodeID: id, Address: address, Version: "v", EncryptionKey: key,
	}); err != nil {
		t.Fatal(err)
	}
}

func prepareRetire(t *testing.T, d *DB, oldKey string) (KeyChange, string) {
	t.Helper()

	ctx := context.Background()

	target, err := encryption.GenerateFileKey(filepath.Join(t.TempDir(), "encryption-new.key"))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(target.Zeroize)

	registerKey(t, d, retireMemberA, "192.0.2.1:7000", oldKey)
	registerKey(t, d, retireMemberB, "192.0.2.2:7000", oldKey)

	st, err := d.EncryptionKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}

	w, err := encryption.Rewrap(target, st.Wraps, st.Keyring, st.KeyringID, testClusterKey(t))
	if err != nil {
		t.Fatal(err)
	}

	if err := d.AddRootWrap(ctx, st, w); err != nil {
		t.Fatal(err)
	}

	registerKey(t, d, retireMemberA, "192.0.2.1:7000", target.Fingerprint())

	if st, err = d.EncryptionKeys(ctx); err != nil {
		t.Fatal(err)
	}

	sealed, next, upgrade, err := d.keys.Rotate(target)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(next.Zeroize)

	change, err := d.PrepareKeyChange(ctx, st, true, sealed, next, upgrade)
	if err != nil {
		t.Fatal(err)
	}

	return change, target.Fingerprint()
}

func TestTheRetireWaitsForEveryMemberToUseTheNewKey(t *testing.T) {
	d := openTestDB(t)
	ctx := context.Background()

	change, target := prepareRetire(t, d, testClusterKey(t).Fingerprint())

	if err := d.ChangeKeys(ctx, change); !errors.Is(err, ErrKeysChanged) {
		t.Fatalf("retire while member B uses the previous key = %v, want %v", err, ErrKeysChanged)
	}

	registerKey(t, d, retireMemberB, "192.0.2.2:7000", target)

	if err := d.ChangeKeys(ctx, change); err != nil {
		t.Fatalf("retire once every member uses %s = %v", target, err)
	}

	st, err := d.EncryptionKeys(ctx)
	if err != nil || len(st.Wraps) != 1 || st.Wraps[0].Fingerprint != target {
		t.Fatalf("wraps after the retire = %+v, %v, want only %s", st.Wraps, err, target)
	}
}
