package db

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ellanetworks/ims/internal/encryption"
)

var ErrStaleDataKey = fmt.Errorf("%w: %w", ErrBusy, ErrKeysChanged)

var resealable = []encryption.Location{jwtSecretAt, cookieKeyAt, joinKeyAt, clientSecretAt}

type ResealedValue struct {
	Table  string `json:"table"`
	Column string `json:"column"`
	Old    []byte `json:"old"`
	New    []byte `json:"new"`
}

type KeyChange struct {
	KeyringSum []byte              `json:"keyring_sum"`
	Term       uint32              `json:"term"`
	Retire     bool                `json:"retire"`
	Wrap       encryption.RootWrap `json:"wrap"`
	Keyring    []byte              `json:"keyring"`
	Upgrade    []byte              `json:"upgrade"`
	Secrets    []ResealedValue     `json:"secrets"`
}

func termBytes(term uint32) []byte {
	return binary.BigEndian.AppendUint32(nil, term)
}

func requireSealed(ctx context.Context, q querier, v []byte) error {
	if v == nil {
		return nil
	}

	term, err := encryption.Term(v)
	if err != nil {
		return fmt.Errorf("%w: a value is not encrypted: %w", ErrInvalid, err)
	}

	var live int
	if err := q.QueryRowContext(ctx, `SELECT count(*) FROM encryption_terms WHERE term = ?`, term).
		Scan(&live); err != nil {
		return err
	}

	if live == 0 {
		return fmt.Errorf("%w: a value is encrypted under the data key term %d, which the cluster no longer uses",
			ErrStaleDataKey, term)
	}

	return nil
}

func (d *DB) ChangeKeys(ctx context.Context, c KeyChange) (err error) {
	ctx, done := d.observe(ctx, "ChangeKeys", poolWrite)
	defer done(&err)

	_, err = submit[struct{}](ctx, d, cmdChangeKeys, c)

	return err
}

func applyChangeKeys(a *applyCtx, p KeyChange) (struct{}, error) {
	if err := validWrap(p.Wrap); err != nil {
		return struct{}{}, err
	}

	switch {
	case len(p.Keyring) == 0:
		return struct{}{}, fmt.Errorf("%w: a key change without a keyring", ErrInvalid)
	case p.Retire && p.Upgrade != nil:
		return struct{}{}, fmt.Errorf("%w: retiring a cluster key leaves no upgrade entry", ErrInvalid)
	case !p.Retire && len(p.Upgrade) == 0:
		return struct{}{}, fmt.Errorf("%w: a rotation without an upgrade entry", ErrInvalid)
	}

	st, err := readEncryptionKeys(a.ctx, a.tx)
	if err != nil {
		return struct{}{}, err
	}

	switch {
	case !st.Initialized():
		return struct{}{}, fmt.Errorf("%w: the cluster has no keys", ErrInvalid)
	case !bytes.Equal(KeyringSum(st.Keyring), p.KeyringSum) || st.ActiveTerm+1 != p.Term:
		return struct{}{}, ErrKeysChanged
	case !p.Retire && len(st.Wraps) != 1:
		return struct{}{}, ErrKeyChange
	case !p.Retire && !sameWrapKey(st.Wraps[0], p.Wrap):
		return struct{}{}, fmt.Errorf("%w: the cluster key is %s", ErrKeysChanged, st.Wraps[0].Fingerprint)
	case p.Retire && (len(st.Wraps) < 2 || !slices.ContainsFunc(st.Wraps, func(w encryption.RootWrap) bool {
		return sameWrapKey(w, p.Wrap)
	})):
		return struct{}{}, ErrKeysChanged
	}

	if p.Retire {
		if err := everyMemberUses(a, p.Wrap.Fingerprint); err != nil {
			return struct{}{}, err
		}
	}

	if err := reseal(a, p.Term, p.Secrets); err != nil {
		return struct{}{}, err
	}

	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM encryption_root_wraps`, nil},
		{
			`INSERT INTO encryption_root_wraps (fingerprint, key_type, mechanism, wrapped_root) VALUES (?, ?, ?, ?)`,
			[]any{p.Wrap.Fingerprint, p.Wrap.Type, p.Wrap.Mechanism, p.Wrap.Wrapped},
		},
		{`UPDATE encryption_keyring SET sealed = ?, active_term = ? WHERE id = 1`, []any{p.Keyring, p.Term}},
		{
			`INSERT INTO encryption_terms (term, upgrade, created_at) VALUES (?, ?, ?)`,
			[]any{p.Term, p.Upgrade, a.leaderTime},
		},
	} {
		if _, err := a.tx.ExecContext(a.ctx, q.sql, q.args...); err != nil {
			return struct{}{}, err
		}
	}

	a.events.Encryption = true

	return struct{}{}, nil
}

func reseal(a *applyCtx, term uint32, values []ResealedValue) error {
	for _, v := range values {
		at := slices.IndexFunc(resealable, func(l encryption.Location) bool {
			return l.Table == v.Table && l.Column == v.Column
		})
		if at < 0 {
			return fmt.Errorf("%w: %s.%s is not a secret", ErrInvalid, v.Table, v.Column)
		}

		if v.New == nil && resealable[at] != clientSecretAt {
			return fmt.Errorf("%w: the %s cannot be cleared", ErrInvalid, v.Table)
		}

		if got, err := encryption.Term(v.New); v.New != nil && (err != nil || got != term) {
			return fmt.Errorf("%w: the %s is not encrypted under term %d", ErrInvalid, v.Table, term)
		}

		res, err := a.tx.ExecContext(a.ctx, `UPDATE `+v.Table+` SET `+v.Column+` = ? WHERE id = 1 AND `+v.Column+` = ?`,
			v.New, v.Old)
		if err != nil {
			return err
		}

		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return fmt.Errorf("%w: the %s changed", ErrKeysChanged, v.Table)
		}

		if v.Table == clientSecretAt.Table {
			a.events.OIDC = true
		}
	}

	return nil
}

func secretLength(at encryption.Location) int {
	for _, k := range secretKeys {
		if k.at == at {
			return k.length
		}
	}

	return jwtSecretLength
}

func (d *DB) resealSecrets(ctx context.Context, next *encryption.Keyring) ([]ResealedValue, error) {
	var out []ResealedValue

	for _, at := range resealable {
		var value []byte

		err := d.reader().QueryRowContext(ctx, `SELECT `+at.Column+` FROM `+at.Table+` WHERE id = 1`).Scan(&value)
		if errors.Is(err, sql.ErrNoRows) || err == nil && value == nil {
			continue
		}

		if err != nil {
			return nil, err
		}

		plain, err := d.keys.Decrypt(value, at)

		switch {
		case err != nil && !undecryptable(err):
			return nil, fmt.Errorf("decrypt the %s: %w", at.Table, err)
		case err != nil && at == clientSecretAt:
			out = append(out, ResealedValue{Table: at.Table, Column: at.Column, Old: value})
			continue
		case err != nil:
			plain = make([]byte, secretLength(at))
			_, _ = rand.Read(plain)
		}

		sealed, err := next.Encrypt(plain, at)
		clear(plain)

		if err != nil {
			return nil, err
		}

		out = append(out, ResealedValue{Table: at.Table, Column: at.Column, Old: value, New: sealed})
	}

	return out, nil
}

func (d *DB) PrepareKeyChange(ctx context.Context, st EncryptionKeys, retire bool, sealed encryption.Sealed,
	next *encryption.Keyring, upgrade encryption.Upgrade,
) (_ KeyChange, err error) {
	ctx, done := d.observe(ctx, "PrepareKeyChange", poolRead)
	defer done(&err)

	if !d.unlocked() {
		return KeyChange{}, ErrKeysLocked
	}

	secrets, err := d.resealSecrets(ctx, next)
	if err != nil {
		return KeyChange{}, err
	}

	c := KeyChange{
		KeyringSum: KeyringSum(st.Keyring), Term: upgrade.Term, Retire: retire, Wrap: sealed.Wrap,
		Keyring: sealed.Keyring, Upgrade: upgrade.Sealed, Secrets: secrets,
	}

	if retire {
		c.Upgrade = nil
	}

	return c, nil
}

func everyMemberUses(a *applyCtx, fingerprint string) error {
	rows, err := a.tx.QueryContext(a.ctx, `SELECT node_id, encryption_key FROM cluster_members
		WHERE encryption_key != ? ORDER BY node_id`, fingerprint)
	if err != nil {
		return err
	}

	defer func() { _ = rows.Close() }()

	var waiting []string

	for rows.Next() {
		var nodeID, key string
		if err := rows.Scan(&nodeID, &key); err != nil {
			return err
		}

		waiting = append(waiting, nodeID+" ("+key+")")
	}

	if err := rows.Err(); err != nil {
		return err
	}

	if len(waiting) > 0 {
		return fmt.Errorf("%w: members %v do not use the cluster key %s", ErrKeysChanged, waiting, fingerprint)
	}

	return nil
}

type forgetUpgrades struct {
	Before int64 `json:"before"`
}

func (d *DB) ForgetUpgrades(ctx context.Context, before time.Time) (err error) {
	ctx, done := d.observe(ctx, "ForgetUpgrades", poolWrite)
	defer done(&err)

	var pending int
	if err := d.reader().QueryRowContext(ctx, `SELECT count(*) FROM encryption_terms WHERE upgrade IS NOT NULL
		AND created_at < ?`, before.UnixNano()).Scan(&pending); err != nil || pending == 0 {
		return err
	}

	_, err = submit[struct{}](ctx, d, cmdForgetUpgrades, forgetUpgrades{Before: before.UnixNano()})

	return err
}

func applyForgetUpgrades(a *applyCtx, p forgetUpgrades) (struct{}, error) {
	_, err := a.tx.ExecContext(a.ctx, `UPDATE encryption_terms SET upgrade = NULL WHERE upgrade IS NOT NULL
		AND created_at < ?`, p.Before)

	return struct{}{}, err
}

func termUsage(ctx context.Context, q querier, term uint32) (int, error) {
	var total int

	for _, at := range resealable {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT count(*) FROM `+at.Table+` WHERE `+at.Column+` IS NOT NULL AND substr(`+
			at.Column+`, 3, 4) = ?`, termBytes(term)).Scan(&n); err != nil {
			return 0, err
		}

		total += n
	}

	return total, nil
}

func (d *DB) UnusedTerms(ctx context.Context, st EncryptionKeys) (_ []uint32, err error) {
	ctx, done := d.observe(ctx, "UnusedTerms", poolRead)
	defer done(&err)

	var unused []uint32

	for _, term := range st.Terms {
		if term == st.ActiveTerm {
			continue
		}

		n, err := termUsage(ctx, d.reader(), term)
		if err != nil {
			return nil, err
		}

		if n == 0 {
			unused = append(unused, term)
		}
	}

	return unused, nil
}

type pruneTerms struct {
	KeyringSum []byte              `json:"keyring_sum"`
	Wrap       encryption.RootWrap `json:"wrap"`
	Keyring    []byte              `json:"keyring"`
	Remove     []uint32            `json:"remove"`
}

func (d *DB) PruneTerms(ctx context.Context, st EncryptionKeys, sealed encryption.Sealed, remove []uint32) (err error) {
	ctx, done := d.observe(ctx, "PruneTerms", poolWrite)
	defer done(&err)

	_, err = submit[struct{}](ctx, d, cmdPruneTerms, pruneTerms{
		KeyringSum: KeyringSum(st.Keyring), Wrap: sealed.Wrap, Keyring: sealed.Keyring, Remove: remove,
	})

	return err
}

func applyPruneTerms(a *applyCtx, p pruneTerms) (struct{}, error) {
	if err := validWrap(p.Wrap); err != nil {
		return struct{}{}, err
	}

	st, err := readEncryptionKeys(a.ctx, a.tx)
	if err != nil {
		return struct{}{}, err
	}

	switch {
	case !st.Initialized() || !bytes.Equal(KeyringSum(st.Keyring), p.KeyringSum):
		return struct{}{}, ErrKeysChanged
	case len(st.Wraps) != 1:
		return struct{}{}, ErrKeyChange
	case !sameWrapKey(st.Wraps[0], p.Wrap) || len(p.Remove) == 0:
		return struct{}{}, ErrKeysChanged
	}

	for _, term := range p.Remove {
		if term == st.ActiveTerm || !slices.Contains(st.Terms, term) {
			return struct{}{}, fmt.Errorf("%w: the term %d cannot be removed", ErrKeysChanged, term)
		}

		n, err := termUsage(a.ctx, a.tx, term)
		if err != nil {
			return struct{}{}, err
		}

		if n > 0 {
			return struct{}{}, fmt.Errorf("%w: %d values still use the term %d", ErrKeysChanged, n, term)
		}

		if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM encryption_terms WHERE term = ?`, term); err != nil {
			return struct{}{}, err
		}
	}

	if _, err := a.tx.ExecContext(a.ctx, `UPDATE encryption_root_wraps SET wrapped_root = ? WHERE fingerprint = ?`,
		p.Wrap.Wrapped, p.Wrap.Fingerprint); err != nil {
		return struct{}{}, err
	}

	if _, err := a.tx.ExecContext(a.ctx, `UPDATE encryption_keyring SET sealed = ? WHERE id = 1`, p.Keyring); err != nil {
		return struct{}{}, err
	}

	a.events.Encryption = true

	return struct{}{}, nil
}

func ReencryptBackup(ctx context.Context, path string, from *encryption.Keyring, to *encryption.Keys) error {
	conn, err := sql.Open("sqlite3", "file:"+path+"?_secure_delete=on")
	if err != nil {
		return err
	}

	defer func() { _ = conn.Close() }()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}

	defer func() { _ = tx.Rollback() }()

	move := func(value []byte, at encryption.Location) ([]byte, error) {
		plain, err := from.Decrypt(value, at)
		if err != nil {
			return nil, err
		}

		defer clear(plain)

		return to.Encrypt(plain, at)
	}

	if err := reencryptRows(ctx, tx, `SELECT id, client_secret FROM oidc WHERE client_secret IS NOT NULL`,
		`UPDATE oidc SET client_secret = ? WHERE id = ?`,
		func(rows *sql.Rows) (int64, []byte, encryption.Location, error) {
			var (
				id    int64
				value []byte
			)

			err := rows.Scan(&id, &value)

			return id, value, clientSecretAt, err
		}, move); err != nil {
		return fmt.Errorf("re-encrypt the OIDC client secret: %w", err)
	}

	return tx.Commit()
}

func reencryptRows(ctx context.Context, tx *sql.Tx, query, update string,
	scan func(*sql.Rows) (int64, []byte, encryption.Location, error),
	move func([]byte, encryption.Location) ([]byte, error),
) error {
	type moved struct {
		id    int64
		value []byte
	}

	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}

	var all []moved

	for rows.Next() {
		id, value, at, err := scan(rows)
		if err != nil {
			_ = rows.Close()
			return err
		}

		sealed, err := move(value, at)
		if err != nil {
			_ = rows.Close()
			return fmt.Errorf("row %d: %w", id, err)
		}

		all = append(all, moved{id, sealed})
	}

	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}

	for _, m := range all {
		if _, err := tx.ExecContext(ctx, update, m.value, m.id); err != nil {
			return err
		}
	}

	return nil
}
