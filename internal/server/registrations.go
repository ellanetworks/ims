package server

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/ellanetworks/ims/internal/api"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/internal/scscf"
	"github.com/ellanetworks/ims/sip"
)

func (v coreView) ListRegistrations(ctx context.Context, search string, page, perPage int) ([]api.RegistrationStatus, int, error) {
	now := time.Now()

	impis, total, err := v.s.database.ListRegisteredIMPIs(ctx, search, now, page, perPage)
	if err != nil {
		return nil, 0, err
	}

	homeDomains := v.s.settings.Get().Operator.HomeDomains()
	out := make([]api.RegistrationStatus, 0, len(impis))

	for _, impi := range impis {
		regs, err := v.s.database.ListRegistrationsByIMPI(ctx, impi)
		if err != nil {
			return nil, 0, err
		}

		flows, err := v.s.database.ListPCSCFRegistrationsByIMPI(ctx, impi)
		if err != nil {
			return nil, 0, err
		}

		out = append(out, registrationStatus(impi, regs, flows, now))
	}

	if err := v.registeredWith(ctx, out, homeDomains, now); err != nil {
		return nil, 0, err
	}

	return out, total, nil
}

// TS 24.229 clause 5.4.3.3
func (v coreView) registeredWith(ctx context.Context, page []api.RegistrationStatus, homeDomains homedomain.Domains, now time.Time) error {
	type ref struct{ reg, set, id int }

	var (
		refs []ref
		uris []sip.URI
	)

	for i, status := range page {
		for j, set := range status.ImplicitRegistrationSets {
			for k, id := range set.Identities {
				if u, err := sip.ParseURI(id.URI); err == nil && !id.Barred {
					refs = append(refs, ref{i, j, k})
					uris = append(uris, u)
				}
			}
		}
	}

	if len(uris) == 0 {
		return nil
	}

	reach, err := scscf.RecipientsOf(ctx, v.s.database, uris, homeDomains)
	if err != nil {
		return err
	}

	for k, r := range refs {
		impi := page[r.reg].IMPI

		var with []string

		for _, reg := range reach[k].Registrations {
			if reg.IMPI != impi && !slices.Contains(with, reg.IMPI) &&
				slices.ContainsFunc(reg.Bindings, func(b db.Binding) bool { return b.ExpiresAt.After(now) }) {
				with = append(with, reg.IMPI)
			}
		}

		slices.Sort(with)
		page[r.reg].ImplicitRegistrationSets[r.set].Identities[r.id].RegisteredWith = with
	}

	return nil
}

func registrationStatus(impi string, regs []db.Registration, flows []db.PCSCFRegistration, now time.Time) api.RegistrationStatus {
	status := api.RegistrationStatus{IMPI: impi, ImplicitRegistrationSets: []api.ImplicitRegistrationSet{}}

	for _, reg := range regs {
		set := api.ImplicitRegistrationSet{
			HSS:        api.HSS{Host: reg.HSS.Host, Realm: reg.HSS.Realm},
			Identities: []api.RegisteredIdentity{},
			Contacts:   []api.RegisteredContact{},
		}

		for _, b := range reg.Bindings {
			if b.ExpiresAt.After(now) {
				set.Contacts = append(set.Contacts, contact(b, flows))
			}
		}

		if len(set.Contacts) == 0 {
			continue
		}

		for _, id := range reg.Identities {
			set.Identities = append(set.Identities, api.RegisteredIdentity{URI: id.URI, DisplayName: id.DisplayName, Barred: id.Barred})
		}

		status.ImplicitRegistrationSets = append(status.ImplicitRegistrationSets, set)
	}

	return status
}

func contact(b db.Binding, flows []db.PCSCFRegistration) api.RegisteredContact {
	d := api.RegisteredContact{
		Contact:        b.Contact.URI,
		Instance:       b.Contact.Instance,
		RegID:          b.Contact.RegID,
		Q:              1,
		RegisteredAt:   b.RegisteredAt,
		ExpiresAt:      b.ExpiresAt,
		SignallingPath: api.SignallingPathUnmonitored,
		Emergency:      b.Emergency,
	}

	if params, err := sip.ParseParams(b.Contact.Params); err == nil {
		d.Q = scscf.QValue(params)

		for _, tag := range []string{"audio", "video"} {
			if params.Has(tag) {
				d.Media = append(d.Media, tag)
			}
		}
	}

	if f, ok := flowOf(b.Contact, flows); ok {
		d.Address = f.UEAddress.String()
		d.Transport = strings.ToLower(f.Transport)
		d.Protected = f.Protected

		switch {
		case f.SignallingLost:
			d.SignallingPath = api.SignallingPathLost
		case f.Policy.ID != "":
			d.SignallingPath = api.SignallingPathMonitored
		}
	}

	return d
}

// TS 24.229 clause 5.2.2.1
func flowOf(c db.Contact, flows []db.PCSCFRegistration) (db.PCSCFRegistration, bool) {
	hops, err := sip.ParseAddressList(c.Path)
	if err != nil || len(hops) == 0 || hops[0].URI.User == "" {
		return db.PCSCFRegistration{}, false
	}

	i := slices.IndexFunc(flows, func(f db.PCSCFRegistration) bool { return f.FlowToken == hops[0].URI.User })
	if i < 0 {
		return db.PCSCFRegistration{}, false
	}

	return flows[i], true
}
