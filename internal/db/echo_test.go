package db

import (
	"errors"
	"testing"

	"github.com/ellanetworks/ims/internal/settings"
)

func TestUpdateOperatorEcho(t *testing.T) {
	d := openTestDB(t)

	before, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	o := before.Operator
	o.Echo = settings.Echo{Enabled: true, Number: "1234"}

	if err := d.UpdateOperator(t.Context(), o); !errors.Is(err, ErrUpgradePending) {
		t.Fatalf("UpdateOperator before the migration = %v, want ErrUpgradePending", err)
	}

	if err := d.Migrate(t.Context(), echoSchema); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	migrated, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if migrated.Operator != before.Operator {
		t.Fatalf("operator after the migration = %+v, want %+v", migrated.Operator, before.Operator)
	}

	if err := d.UpdateOperator(t.Context(), o); err != nil {
		t.Fatalf("UpdateOperator: %v", err)
	}

	got, err := d.GetSettings(t.Context())
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}

	if got.Operator != o {
		t.Fatalf("operator = %+v, want %+v", got.Operator, o)
	}

	o.Echo.Enabled = false

	if err := d.UpdateOperator(t.Context(), o); err != nil {
		t.Fatalf("UpdateOperator: %v", err)
	}

	if got, _ := d.GetSettings(t.Context()); got.Operator.Echo != (settings.Echo{Number: "1234"}) {
		t.Fatalf("echo = %+v, want off with its number kept", got.Operator.Echo)
	}
}
