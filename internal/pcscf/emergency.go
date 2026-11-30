package pcscf

import (
	"context"
	"log/slog"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/emergency"
	"github.com/ellanetworks/ims/internal/homedomain"
	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/imsxml"
)

func (p *PCSCF) emergencyList() emergency.List {
	if p.cfg.Emergency != nil {
		return p.cfg.Emergency()
	}

	return emergency.NewList(settings.DefaultEmergency(), homedomain.New(p.cfg.HomeDomain))
}

// TS 24.229 clause 5.1.6.2
func emergencyRegister(req *sip.Request) bool {
	contacts, err := req.Header.Contacts()
	if err != nil {
		return false
	}

	for _, c := range contacts {
		if c.URI.Params.Has("sos") {
			return true
		}
	}

	return false
}

// TS 24.229 clause 5.2.10.3
// TS 24.229 clause 5.2.10.4
// TS 24.229 clause 5.2.10.5
func (p *PCSCF) emergencyRequest(ctx context.Context, req, out *sip.Request, reg db.PCSCFRegistration) *sip.Response {
	l := p.emergencyList()

	m, ok := l.Match(out.URI)
	if !ok {
		if !reg.Emergency {
			return nil
		}

		p.log.WarnContext(ctx, "non-emergency request over an emergency registration refused", slog.String("impi", reg.IMPI),
			slog.String("method", req.Method), slog.String("uri", out.URI.String()))

		return sip.NewResponse(req, 403, "")
	}

	attrs := []any{
		slog.String("impi", reg.IMPI), slog.String("method", req.Method), slog.String("uri", out.URI.String()),
		slog.String("urn", m.URN), slog.Bool("emergency_registration", reg.Emergency),
	}

	switch {
	case !l.Enabled():
		p.log.WarnContext(ctx, "emergency request refused: emergency calls are disabled", attrs...)
		return p.alternativeService(req, reg, l.Reason(), m, "")
	case !reg.Emergency && m.Action == settings.EmergencyAlternativeService:
		p.log.InfoContext(ctx, "emergency number answered with a request for an emergency registration", attrs...)
		return p.alternativeService(req, reg, l.Reason(), m, imsxml.ActionEmergencyRegistration)
	default:
		p.log.WarnContext(ctx, "emergency request refused: no E-CSCF", attrs...)
		return p.alternativeService(req, reg, l.Reason(), m, "")
	}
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
