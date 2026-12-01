package ibcf

import (
	"context"
	"log/slog"
	"time"

	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/b2bua"
	"github.com/ellanetworks/ims/sip/pidf"
	"github.com/ellanetworks/ims/sip/ua"
	"github.com/ellanetworks/ims/sip/xmltree"
)

// RFC 4412 section 3.1
// RFC 7135 section 3.2
const emergencyPriority = "esnet.1"

const anonymousEntity = "pres:anonymous@anonymous.invalid"

// TS 24.229 clause 5.11.2
// RFC 6442 section 3.1
var towardsPSAP = []string{"geolocation", "geolocation-routing", "p-access-network-info"}

// RFC 6442 section 4.3
// RFC 6442 section 4.4
var fromPSAP = []string{"geolocation-error"}

type emergencyCall struct {
	route       settings.EmergencyRoute
	uncertainty float64
	asserted    []sip.Address
	locations   []sip.BodyPart
	geolocation []string
	network     *networkLocation
	located     bool
	data        []sip.BodyPart
	callInfo    []string
}

type networkLocation struct {
	part        sip.BodyPart
	geolocation string
}

// TS 24.229 clause 5.11.2
func (b *IBCF) emergencyExit(ctx context.Context, r *ua.Request, privacy sip.Privacy) ([]settings.Trunk, exit, bool) {
	in := r.Message()
	st := b.cfg.Settings()

	id, _ := emergencyRouteOf(in)

	route, ok := st.EmergencyRoute(id)
	if !ok {
		b.log.ErrorContext(ctx, "emergency call refused: unknown emergency route", slog.String("route", id))

		_ = r.Reject(480)

		return nil, exit{}, false
	}

	trunks := b.cfg.BGCF.EmergencyTrunks(route)
	if len(trunks) == 0 {
		b.log.ErrorContext(ctx, "emergency call refused: no enabled emergency trunk on the route", slog.String("route", route.Name))

		_ = r.Reject(480)

		return nil, exit{}, false
	}

	asserted, _ := in.Header.Addresses("P-Asserted-Identity")

	e, err := b.additionalData(in, st, asserted)
	if err != nil {
		b.log.ErrorContext(ctx, "emergency call refused: additional data not built", slog.Any("error", err))

		_ = r.Reject(500)

		return nil, exit{}, false
	}

	e.route = route

	if e.uncertainty > 0 {
		b.cfg.Records.Located(icidOf(in.Header), emergency.MethodCell, e.uncertainty)
	}

	x := exit{number: in.URI, privacy: privacy, emergency: e}

	if len(asserted) > 0 {
		x.caller = asserted[0]

		for _, a := range asserted {
			if a.URI.IsTel() {
				x.caller = a
				break
			}
		}
	} else {
		x.caller, _ = sip.ParseAddress(anonymous)
	}

	b.log.InfoContext(ctx, "emergency call to the PSAP trunks", slog.String("route", route.Name), slog.Int("trunks", len(trunks)),
		slog.Bool("network_location", e.uncertainty > 0))

	return trunks, x, true
}

func emergencyRouteOf(in *sip.Request) (string, bool) {
	routes, err := in.Header.Routes()
	if err != nil {
		return "", false
	}

	for _, r := range routes {
		if id, ok := r.URI.Params.Get(emergency.RouteParam); ok {
			return id, true
		}
	}

	return "", false
}

// TS 24.229 clause 5.11.2
// RFC 6442 section 3.1
// RFC 6442 section 4.1
// RFC 8787 section 4
// RFC 6881 section 6.9
// RFC 7852 section 6.1
func (b *IBCF) additionalData(in *sip.Request, st settings.Settings, asserted []sip.Address) (*emergencyCall, error) {
	home := b.cfg.Home.Primary()
	reference := sip.NewContentID(home)
	provider := st.Emergency.Provider.Effective(home)

	e := &emergencyCall{asserted: asserted, geolocation: in.Header.Values("Geolocation")}

	parts, err := in.Content().Split()
	if err != nil {
		return nil, err
	}

	for _, p := range parts {
		if p.MediaType() == pidf.ContentType {
			e.locations = append(e.locations, p)
		}
	}

	if report, ok := emergency.ReportedCell(in.Header); ok && report.Network {
		if loc, ok := cellLocation(st.CellLocations, report.Cell); ok {
			body, err := emergency.NetworkLocation{
				Entity: entity(asserted), Reference: reference, Location: loc, Provider: provider, At: time.Now(),
			}.Encode()
			if err != nil {
				return nil, err
			}

			id := sip.NewContentID(home)
			e.network = &networkLocation{part: emergency.Part(pidf.ContentType, body, id), geolocation: "<cid:" + id + ">;loc-src=" + home}
			e.uncertainty, e.located = loc.Radius, true
		}
	}

	for _, block := range []struct {
		contentType, purpose string
		root                 *xmltree.Element
	}{
		{emergency.ProviderInfoType, emergency.ProviderInfoPurpose, emergency.ProviderInfo(provider, reference)},
		{emergency.ServiceInfoType, emergency.ServiceInfoPurpose, emergency.ServiceInfo(reference)},
	} {
		body, err := xmltree.Marshal(block.root)
		if err != nil {
			return nil, err
		}

		id := sip.NewContentID(home)
		e.data = append(e.data, emergency.Part(block.contentType, body, id))
		e.callInfo = append(e.callInfo, "<cid:"+id+">;purpose="+block.purpose)
	}

	return e, nil
}

func cellLocation(locations []settings.CellLocation, cell settings.Cell) (settings.CellLocation, bool) {
	for _, l := range locations {
		if l.Cell == cell {
			return l, true
		}
	}

	return settings.CellLocation{}, false
}

// RFC 3863 section 4.1.1
func entity(asserted []sip.Address) string {
	for _, a := range asserted {
		if a.URI.IsSIP() && a.URI.User != "" {
			return "pres:" + a.URI.User + "@" + a.URI.Host
		}
	}

	return anonymousEntity
}

// TS 24.229 clause 5.11.2
// RFC 4412 section 3.1
// RFC 7852 section 6.1
func (b *IBCF) toPSAP(c *call, next target, callID, fromTag string) (*sip.Request, error) {
	in, x, e := c.initial, c.exit, c.exit.emergency

	out := sip.NewRequest("INVITE", x.number.Clone())

	from := x.caller
	if withholds(x.privacy) || x.privacy.Has(sip.PrivacyUser) && !x.privacy.Has(sip.PrivacyNone) {
		from, _ = sip.ParseAddress(anonymous)
	}

	from = from.Clone()
	from.Params.Set("tag", fromTag)

	out.Header.Add("From", from.String())
	out.Header.Add("To", "<"+x.number.String()+">")
	out.Header.Add("Call-ID", callID)

	for _, a := range e.asserted {
		out.Header.Add("P-Asserted-Identity", a.String())
	}

	if len(x.privacy) > 0 {
		out.Header.Add("Privacy", x.privacy.String())
	}

	out.Header.Add("Contact", b.contact(next.local, next.server.Transport).String())
	out.Header.Add("Resource-Priority", emergencyPriority)

	parts := append([]sip.BodyPart{ua.SDP(nil)}, e.locations...)

	for _, v := range e.geolocation {
		out.Header.Add("Geolocation", v)
	}

	if e.network != nil {
		out.Header.Add("Geolocation", e.network.geolocation)
		parts = append(parts, e.network.part)
	}

	for _, v := range e.callInfo {
		out.Header.Add("Call-Info", v)
	}

	out.SetBodies(append(parts, e.data...)...)

	if err := forwards(in, out); err != nil {
		return nil, err
	}

	return out, nil
}

// RFC 6442 section 4.1
// RFC 6442 section 4.3
func (b *IBCF) withoutNetworkLocation(ctx context.Context, c *call, f b2bua.Failure) bool {
	e := c.exit.emergency
	if e == nil || e.network == nil || f.Response == nil || f.Response.StatusCode != 424 {
		return false
	}

	e.network, e.uncertainty = nil, 0

	b.cfg.Records.Located(c.icid, "", 0)
	c.route.again()

	c.mu.Lock()
	c.callID = ""
	c.mu.Unlock()

	b.log.WarnContext(ctx, "the PSAP rejected the network location: calling again without it",
		slog.String("route", e.route.Name), slog.String("geolocation_error", f.Response.Header.Get("Geolocation-Error")))

	return true
}
