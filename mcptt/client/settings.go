package client

import (
	"context"
	"errors"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/pocsettings"
	"github.com/ellanetworks/ims/sip/ua"
)

var ErrNoToken = errors.New("client: no access token")

// TS 24.379 clause 7.2.1A
// TS 24.379 clause 7.2.2
// TS 33.180 clause 5.1.3.2.1
func (c *Client) Authorise(ctx context.Context, done func(res *sip.Response, err error)) error {
	info, ok := c.authorisation()
	if !ok {
		return ErrNoToken
	}

	mode := pocsettings.Automatic
	if c.cfg.Manual {
		mode = pocsettings.Manual
	}

	doc, err := pocsettings.Encode(pocsettings.Settings{Entities: []pocsettings.Entity{{
		ID: c.cfg.ClientID, AnswerMode: &pocsettings.AnswerModeSettings{AnswerMode: mode},
	}}})
	if err != nil {
		return err
	}

	req, err := c.settings(maxExpires)
	if err != nil {
		return err
	}

	req.SetBodies(info, sip.NewBodyPart(pocsettings.ContentType, doc))

	return c.cfg.Agent.Request(ctx, req, func(res *sip.Response, err error) {
		if err == nil && res.IsSuccess() {
			c.mu.Lock()
			c.etag = res.Header.Get("SIP-ETag")
			c.mu.Unlock()
		}

		if done != nil {
			done(res, err)
		}
	}, ua.On(c.st))
}

// TS 24.379 clause 7.2.1A
// RFC 3903 section 4.5
func (c *Client) SignOff(ctx context.Context, done func(res *sip.Response, err error)) error {
	req, err := c.settings("0")
	if err != nil {
		return err
	}

	c.mu.Lock()
	etag := c.etag
	c.etag = ""
	c.mu.Unlock()

	if etag != "" {
		req.Header.Set("SIP-If-Match", etag)
	} else {
		b, err := mcpttinfo.Encode(mcpttinfo.Info{Params: &mcpttinfo.Params{ClientID: mcpttinfo.Text(c.cfg.ClientID)}})
		if err != nil {
			return err
		}

		req.SetBodies(sip.NewBodyPart(mcpttinfo.ContentType, b))
	}

	return c.cfg.Agent.Request(ctx, req, func(res *sip.Response, err error) {
		if done != nil {
			done(res, err)
		}
	}, ua.On(c.st))
}

// TS 24.379 clause 7.2.1A
func (c *Client) settings(expires string) (*sip.Request, error) {
	req := sip.NewRequest("PUBLISH", c.cfg.ParticipatingPSI)
	req.Header.Set("To", sip.Address{URI: c.cfg.ParticipatingPSI}.String())
	req.Header.Set("Event", pocsettings.Event)
	req.Header.Set("Expires", expires)

	if err := c.originate(req); err != nil {
		return nil, err
	}

	return req, nil
}
