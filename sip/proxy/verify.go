package proxy

import (
	"context"
	"slices"

	"github.com/ellanetworks/ims/sip"
)

// TS 24.229 clause 5.2.6.4.4
// TS 24.229 clause 5.2.6.4.6
// TS 24.229 clause 5.2.6.4.8
// TS 24.229 clause 5.2.6.4.10
// TS 24.229 clause 5.2.6.4.12
func (b *branch) verify(ctx context.Context, res *sip.Response) {
	if b.c.tx != nil && !sameVias(res.Header, b.c.tx.Request().Header) {
		replaceAll(&res.Header, "Via", b.c.tx.Request().Header.Values("Via"))
		b.replaced(ctx, "Via")
	}

	if b.rr == nil || res.StatusCode <= 100 || res.StatusCode >= 300 {
		return
	}

	if !keepsRecordRoute(res.Header, b.out.Header) {
		replaceAll(&res.Header, "Record-Route", b.out.Header.Values("Record-Route"))
		b.replaced(ctx, "Record-Route")
	}
}

func (b *branch) replaced(ctx context.Context, name string) {
	if b.onReplaced != nil {
		b.onReplaced(ctx, name)
	}
}

func sameVias(got, want sip.Header) bool {
	g, err := got.Vias()
	if err != nil {
		return false
	}

	w, err := want.Vias()
	if err != nil {
		return false
	}

	return slices.EqualFunc(g, w, func(x, y sip.Via) bool { return x.String() == y.String() })
}

// RFC 3261 section 12.1.1
func keepsRecordRoute(got, sent sip.Header) bool {
	g, err := got.RecordRoutes()
	if err != nil && got.Has("Record-Route") {
		return false
	}

	s, err := sent.RecordRoutes()
	if err != nil {
		return false
	}

	if len(g) < len(s) {
		return false
	}

	return slices.EqualFunc(g[len(g)-len(s):], s, func(x, y sip.Address) bool { return sameHop(x.URI, y.URI) })
}

func sameHop(a, b sip.URI) bool {
	if !a.Equivalent(b) || len(a.Params) != len(b.Params) {
		return false
	}

	for _, p := range a.Params {
		if !b.Params.Has(p.Name) {
			return false
		}
	}

	return true
}

func replaceAll(h *sip.Header, name string, values []string) {
	h.Del(name)

	fields := make([]sip.Field, len(values))
	for i, v := range values {
		fields[i] = sip.Field{Name: name, Value: v}
	}

	h.InsertTop(fields...)
}
