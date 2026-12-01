package pcscf

import (
	"context"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/internal/policy"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/imsxml"
	"github.com/ellanetworks/ims/sip/proxy"
)

const EmergencyLocationWait = 500 * time.Millisecond

func (p *PCSCF) emergencyList() emergency.List {
	if p.cfg.Emergency != nil {
		return p.cfg.Emergency()
	}

	return emergency.NewList(settings.DefaultEmergency(), homedomain.New(p.cfg.HomeDomain))
}

// TS 24.229 clause 5.2.10.3
// TS 24.229 clause 5.2.10.4
// TS 24.229 clause 5.2.10.5
func (p *PCSCF) emergencyRequest(ctx context.Context, req, out *sip.Request, reg db.PCSCFRegistration) (*sip.Response,
	*emergency.Match,
) {
	l := p.emergencyList()

	m, ok := l.Match(out.URI)
	if !ok {
		if !reg.Emergency {
			return nil, nil
		}

		p.log.WarnContext(ctx, "non-emergency request over an emergency registration refused", slog.String("impi", reg.IMPI),
			slog.String("method", req.Method), slog.String("uri", out.URI.String()))

		return sip.NewResponse(req, 403, ""), nil
	}

	attrs := []any{
		slog.String("impi", reg.IMPI), slog.String("method", req.Method), slog.String("uri", out.URI.String()),
		slog.String("urn", m.URN), slog.Bool("emergency_registration", reg.Emergency),
	}

	switch {
	case !l.Enabled():
		p.log.WarnContext(ctx, "emergency request refused: emergency calls are disabled", attrs...)
		return p.alternativeService(req, reg, l.Reason(), m, ""), nil
	case !reg.Emergency && m.Action == settings.EmergencyAlternativeService:
		p.log.InfoContext(ctx, "emergency number answered with a request for an emergency registration", attrs...)
		return p.alternativeService(req, reg, l.Reason(), m, imsxml.ActionEmergencyRegistration), nil
	case p.cfg.ECSCFPort == 0:
		p.log.WarnContext(ctx, "emergency request refused: no E-CSCF", attrs...)
		return p.alternativeService(req, reg, l.Reason(), m, ""), nil
	}

	p.log.InfoContext(ctx, "emergency request", attrs...)

	return nil, &m
}

// TS 24.229 clause 5.2.10.3
// TS 24.229 clause 5.2.10.4
func (p *PCSCF) toECSCF(out *sip.Request, local netip.Addr, m emergency.Match, transport sip.Transport) proxy.Target {
	out.URI = m.URI()

	e := sip.URI{Scheme: "sip", Host: sip.FormatHost(local.Unmap()), Port: p.cfg.ECSCFPort}
	e.Params.Set("lr", "")

	out.Header.Del("Route")
	out.Header.Add("Route", "<"+e.String()+">")

	return proxy.Target{Flow: sip.Flow{
		Transport: transport,
		Local:     netip.AddrPortFrom(local, p.cfg.Port),
		Remote:    netip.AddrPortFrom(local, p.cfg.ECSCFPort),
	}}
}

// TS 24.229 clause 5.2.10.3
func emergencyIdentities(asserted, associated []string) []string {
	var haveSIP, haveTel bool

	for _, a := range asserted {
		if strings.HasPrefix(strings.ToLower(a), "tel:") {
			haveTel = true
		} else {
			haveSIP = true
		}
	}

	for _, a := range associated {
		isTel := strings.HasPrefix(strings.ToLower(a), "tel:")
		if isTel && !haveTel || !isTel && !haveSIP {
			return append(asserted, a)
		}
	}

	return asserted
}

// TS 29.214 clause A.10.2
// TS 29.514 clause 4.2.2.18
func (p *PCSCF) locate(ctx context.Context, c *call, d *proxy.Dialog) *policy.Location {
	cr := c.policy
	if cr == nil {
		return nil
	}

	start := time.Now()
	deadline := start.Add(EmergencyLocationWait)
	attrs := []any{slog.String("dialog", d.ID()), slog.String("impi", cr.key.impi)}

	if err := p.callAARBy(ctx, c, d, nil, deadline, false); err != nil {
		p.log.WarnContext(ctx, "emergency call forwarded without its network location: no policy session",
			append(attrs, slog.Any("error", err))...)

		return nil
	}

	wait := time.NewTimer(time.Until(deadline))
	defer wait.Stop()

	select {
	case loc := <-cr.located:
		if loc == nil {
			p.log.WarnContext(ctx, "emergency call forwarded without its network location: none reported", attrs...)
		} else {
			p.log.InfoContext(ctx, "emergency call located", append(attrs, slog.String("cell", loc.CellID),
				slog.Duration("wait", time.Since(start)))...)
		}

		return loc
	case <-wait.C:
		p.log.WarnContext(ctx, "emergency call forwarded without its network location: none in time", attrs...)
		return nil
	case <-ctx.Done():
		return nil
	}
}

// TS 24.229 clause 7.2A.4.3
func networkPANI(loc *policy.Location) (string, bool) {
	if loc == nil || loc.MCC == "" || loc.MNC == "" || loc.TAC == "" {
		return "", false
	}

	var class string

	switch len(loc.CellID) {
	case 7:
		class = "3GPP-E-UTRAN"
	case 9:
		class = "3GPP-NR"
	default:
		return "", false
	}

	v := class + ";utran-cell-id-3gpp=" + loc.MCC + loc.MNC + loc.TAC + loc.CellID + ";network-provided"

	if tz := loc.TimeZone; tz != nil {
		sign, offset := "+", tz.Offset
		if offset < 0 {
			sign, offset = "-", -offset
		}

		v += fmt.Sprintf(";local-time-zone=\"UTC%s%02d:%02d\";daylight-saving-time=\"%02d\"", sign, int(offset.Hours()),
			int(offset.Minutes())%60, tz.Daylight)
	}

	return v, true
}

// TS 24.229 clause 5.2.10.5
func (p *PCSCF) alternativeService(req *sip.Request, reg db.PCSCFRegistration, reason string, m emergency.Match,
	action string,
) *sip.Response {
	res := sip.NewResponse(req, 380, "")
	res.Header.Set("P-Asserted-Identity", "<"+pathURI(reg.FlowToken, reg.PCSCFAddress, p.cfg.Port).String()+">")
	res.Header.Set("Contact", "<"+m.URI().String()+">")

	doc := imsxml.Emergency(reason)
	doc.AlternativeService.Action = action

	body, err := imsxml.Encode(doc)
	if err != nil {
		p.log.Error("encode the 380 (Alternative Service) body", slog.Any("error", err))
		return res
	}

	res.SetBody(imsxml.ContentType, body)

	return res
}
