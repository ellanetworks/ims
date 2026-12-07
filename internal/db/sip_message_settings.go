package db

import (
	"context"
	"fmt"

	"github.com/ellanetworks/ims/internal/settings"
)

const sipMessagesSchema = 5

func sipMessageSettings(ctx context.Context, q querier, schema int) (settings.SIPMessages, error) {
	if schema < sipMessagesSchema {
		return settings.DefaultSIPMessages(), nil
	}

	var m settings.SIPMessages
	if err := q.QueryRowContext(ctx, `SELECT enabled, retention_days, max_size_gb FROM sip_message_settings WHERE id = 1`).Scan(
		&m.Enabled, &m.RetentionDays, &m.MaxSizeGB); err != nil {
		return settings.SIPMessages{}, fmt.Errorf("get SIP message settings: %w", err)
	}

	return m, nil
}

func (d *DB) UpdateSIPMessages(ctx context.Context, m settings.SIPMessages) (err error) {
	ctx, done := d.observe(ctx, "UpdateSIPMessages", poolWrite)
	defer done(&err)

	return submitSettings(ctx, d, cmdUpdateSIPMessages, m, "update SIP message settings")
}

func applyUpdateSIPMessages(a *applyCtx, m settings.SIPMessages) (struct{}, error) {
	_, err := a.tx.ExecContext(a.ctx, `UPDATE sip_message_settings SET enabled = ?, retention_days = ?, max_size_gb = ?
		WHERE id = 1`, m.Enabled, m.RetentionDays, m.MaxSizeGB)

	return settingsChanged(a, err)
}

func init() {
	register(cmdUpdateSIPMessages, handle(applyUpdateSIPMessages))
}
