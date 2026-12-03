package scscf

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/core/diameter/cx"
	"github.com/ellanetworks/core/diameter/tgpp"
	"github.com/ellanetworks/ims/sip/reginfo"
)

// TS 29.228 clause 6.1.3
// TS 24.229 clause 5.4.8.4
func (r *Registrar) Terminate(ctx context.Context, rtr cx.RegistrationTerminationRequest) (cx.RegistrationTermination, error) {
	ctx, done, ok := r.begin(ctx)
	if !ok {
		return cx.RegistrationTermination{}, errors.New("registrar closed")
	}

	defer done()

	ctx, cancel := context.WithTimeout(ctx, CxLockTimeout)
	defer cancel()

	impis := []string{rtr.PrivateIdentity}

	for _, impi := range rtr.AssociatedIdentities {
		if !slices.Contains(impis, impi) {
			impis = append(impis, impi)
		}
	}

	keys := make([]string, 0, len(rtr.PublicIdentities))
	for _, impu := range rtr.PublicIdentities {
		keys = append(keys, identityKeyOf(impu))
	}

	for _, impi := range impis {
		r.dropUnregistered(ctx, impi, rtr.PublicIdentities)
	}

	var (
		out       []*outgoing
		kept      []cx.EmergencyIdentity
		requested int
	)

	for _, impi := range impis {
		t, err := r.terminate(ctx, impi, keys, rtr.Reason.Code)

		out = append(out, t.out...)
		kept = append(kept, t.emergency...)
		requested += t.requested

		if err != nil {
			r.send(ctx, out)
			return cx.RegistrationTermination{}, err
		}
	}

	r.send(ctx, out)

	a := cx.RegistrationTermination{AssociatedIdentities: impis[1:]}

	if rtr.Reason.Code != cx.ReasonPermanentTermination && rtr.Reason.Code != cx.ReasonRemoveSCSCF || len(kept) == 0 {
		return a, nil
	}

	a.EmergencyIdentities = kept
	a.Result = tgpp.Result{Code: diameter.ResultLimitedSuccess}

	if len(kept) >= requested {
		a.Result = tgpp.Result{Code: diameter.ResultUnableToComply}
	}

	return a, nil
}

type termination struct {
	out       []*outgoing
	emergency []cx.EmergencyIdentity
	requested int
}

// TS 29.228 clause 6.1.3
func emergencyIdentities(st *state, keys []string) (kept []cx.EmergencyIdentity, requested int) {
	for _, reg := range st.regs {
		if !st.registered(&reg) {
			continue
		}

		emergency := st.emergencyRegistered(&reg)

		for _, id := range reg.Identities {
			if len(keys) > 0 && !slices.Contains(keys, id.Key) {
				continue
			}

			requested++

			if emergency {
				kept = append(kept, cx.EmergencyIdentity{PrivateIdentity: st.impi, PublicIdentity: id.URI})
			}
		}
	}

	return kept, requested
}

// TS 24.229 clause 5.4.1.5
// TS 24.229 clause 5.4.8.4
func (r *Registrar) terminate(ctx context.Context, impi string, keys []string, reason cx.ReasonCode) (termination, error) {
	if err := r.lock(ctx, impi); err != nil {
		return termination{}, err
	}

	defer r.unlock(impi)

	st, err := r.load(ctx, impi)
	if err != nil {
		return termination{}, err
	}

	var t termination

	t.emergency, t.requested = emergencyIdentities(st, keys)

	if reason == cx.ReasonRemoveSCSCF {
		r.log.DebugContext(ctx, "RTR REMOVE_S-CSCF: no profile kept", slog.String("impi", impi))
		return t, nil
	}

	event, subReason := reginfo.Rejected, reasonRejected
	if reason == cx.ReasonServerChange {
		event, subReason = reginfo.Deactivated, reasonDeactivated
	}

	ch := change{reason: subReason}

	if reason == cx.ReasonServerChange {
		keys = nil
	}

	for _, reg := range st.regs {
		if len(keys) > 0 && !slices.ContainsFunc(keys, func(k string) bool { return holds(reg.Identities, k) }) {
			continue
		}

		removed := normal(st.live(reg.Bindings))
		if len(removed) == 0 {
			continue
		}

		rm, _, err := r.removeBindings(ctx, st, reg, removed, event)
		if err != nil {
			return termination{}, err
		}

		if len(rm.bindings) > 0 {
			ch.removed = append(ch.removed, rm)
		}

		r.log.InfoContext(ctx, "registration terminated by the HSS", slog.String("impi", impi), slog.String("impu", reg.IMPU),
			slog.String("reason", reason.String()))
	}

	r.releaseCalls(ctx, st, ch.removed)

	if reason != cx.ReasonNewServerAssigned {
		if len(ch.removed) == 0 {
			return t, nil
		}

		for _, rm := range ch.removed {
			r.deregistered(ctx, rm)
		}

		t.out = r.notifyChange(ctx, impi, ch)

		return t, nil
	}

	for _, rm := range ch.removed {
		if rm.ended {
			r.forgetASs(setKeys(rm.reg))
		}
	}

	if after, err := r.load(ctx, impi); err == nil && !after.any() {
		subs, err := r.cfg.DB.ListRegSubscriptions(ctx, impi)
		if err != nil {
			return termination{}, err
		}

		for _, s := range subs {
			r.dropSubscription(ctx, s)
		}
	}

	return t, nil
}
