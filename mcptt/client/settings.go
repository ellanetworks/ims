package client

import (
	"context"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/mcpttinfo"
	"github.com/ellanetworks/ims/sip/pocsettings"
	"github.com/ellanetworks/ims/sip/ua"
	"github.com/ellanetworks/ims/sip/xmltree"
)

var ErrNoToken = errors.New("client: no access token")

// TS 24.379 clause 7.4.1.2.2
const mcsSettings = "urn:3gpp:mcsSettings:1.0"

// TS 24.379 clause 7.2.1A
// TS 24.379 clause 7.2.2
// TS 33.180 clause 5.1.3.2.1
// RFC 3903 section 4.2
// RFC 3903 section 4.4
func (c *Client) Authorise(ctx context.Context, done func(res *sip.Response, err error)) error {
	info, ok := c.authorisation()
	if !ok {
		return ErrNoToken
	}

	doc, err := c.pocSettings()
	if err != nil {
		return err
	}

	c.mu.Lock()
	etag := c.etag
	c.mu.Unlock()

	return c.authorise(ctx, []sip.BodyPart{info, doc}, etag, done)
}

// RFC 3903 section 5
func (c *Client) authorise(ctx context.Context, bodies []sip.BodyPart, etag string, done func(res *sip.Response, err error)) error {
	req, err := c.settings(maxExpires)
	if err != nil {
		return err
	}

	if etag != "" {
		req.Header.Set("SIP-If-Match", etag)
	}

	req.SetBodies(bodies...)

	return c.cfg.Agent.Request(ctx, req, func(res *sip.Response, err error) {
		if err == nil && res.StatusCode == 412 && etag != "" {
			c.discard(etag)

			if err := c.authorise(ctx, bodies, "", done); err != nil && done != nil {
				done(nil, err)
			}

			return
		}

		if err == nil && res.IsSuccess() {
			c.authorisedBy(res)
		}

		if done != nil {
			done(res, err)
		}
	}, ua.On(c.st))
}

// TS 24.379 clause 7.2.2
// TS 24.379 clause 7.4.1.2.2
func (c *Client) pocSettings() (sip.BodyPart, error) {
	mode := pocsettings.Automatic
	if c.cfg.Manual {
		mode = pocsettings.Manual
	}

	index := xmltree.New(mcsSettings, "selected-user-profile-index",
		xmltree.New(mcsSettings, "user-profile-index", xmltree.Text(strconv.FormatUint(uint64(c.cfg.ProfileIndex), 10))))
	multiplex := xmltree.New(mcsSettings, "multiplex-support", xmltree.Text("false"))

	doc, err := pocsettings.Encode(pocsettings.Settings{Entities: []pocsettings.Entity{{
		ID:         c.cfg.ClientID,
		AnswerMode: &pocsettings.AnswerModeSettings{AnswerMode: mode},
		Other:      []*xmltree.Element{index, multiplex},
	}}})
	if err != nil {
		return sip.BodyPart{}, err
	}

	return sip.NewBodyPart(pocsettings.ContentType, doc), nil
}

// RFC 3903 section 4.1
// RFC 3903 section 4.2
func (c *Client) authorisedBy(res *sip.Response) {
	etag, ok, err := res.Header.SIPETag()
	if !ok || err != nil {
		return
	}

	secs, err := res.Header.Expires()
	if err != nil {
		secs = math.MaxUint32
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.etag = etag

	if c.renew != nil {
		c.renew.Stop()
		c.renew = nil
	}

	if secs == 0 || secs == math.MaxUint32 {
		return
	}

	c.renew = c.st.AfterFunc(time.Duration(secs)*time.Second/2, func() { c.refreshAuthorisation(etag) })
}

// RFC 3903 section 5
func (c *Client) discard(etag string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.etag == etag {
		c.etag = ""
	}
}

// RFC 3903 section 4.3
// RFC 3903 section 5
func (c *Client) refreshAuthorisation(etag string) {
	c.mu.Lock()
	current := c.etag == etag
	c.mu.Unlock()

	if !current {
		return
	}

	report := func(res *sip.Response, err error) { c.emit(Event{Kind: EventAuthorisation, Response: res, Err: err}) }

	req, err := c.settings(maxExpires)
	if err != nil {
		report(nil, err)
		return
	}

	req.Header.Set("SIP-If-Match", etag)

	err = c.cfg.Agent.Request(context.Background(), req, func(res *sip.Response, err error) {
		switch {
		case err == nil && res.StatusCode == 412:
			c.discard(etag)

			if err := c.Authorise(context.Background(), report); err != nil {
				report(nil, err)
			}

			return
		case err == nil && res.IsSuccess():
			c.authorisedBy(res)
		}

		report(res, err)
	}, ua.On(c.st))
	if err != nil {
		report(nil, err)
	}
}

// TS 24.379 clause 7.2.1A
func (c *Client) SignOff(ctx context.Context, done func(res *sip.Response, err error)) error {
	c.mu.Lock()
	etag := c.etag
	c.etag = ""

	if c.renew != nil {
		c.renew.Stop()
		c.renew = nil
	}
	c.mu.Unlock()

	return c.signOff(ctx, etag, done)
}

// RFC 3903 section 4.5
// RFC 3903 section 5
func (c *Client) signOff(ctx context.Context, etag string, done func(res *sip.Response, err error)) error {
	if etag == "" {
		return c.signOffClient(ctx, done)
	}

	req, err := c.settings("0")
	if err != nil {
		return err
	}

	req.Header.Set("SIP-If-Match", etag)

	return c.cfg.Agent.Request(ctx, req, func(res *sip.Response, err error) {
		if err == nil && res.StatusCode == 412 {
			if err := c.signOffClient(ctx, done); err != nil && done != nil {
				done(nil, err)
			}

			return
		}

		if done != nil {
			done(res, err)
		}
	}, ua.On(c.st))
}

// TS 24.379 clause 7.2.1A
// TS 24.379 clause 7.3.5
func (c *Client) signOffClient(ctx context.Context, done func(res *sip.Response, err error)) error {
	req, err := c.settings("0")
	if err != nil {
		return err
	}

	b, err := mcpttinfo.Encode(mcpttinfo.Info{Params: &mcpttinfo.Params{ClientID: mcpttinfo.Text(c.cfg.ClientID)}})
	if err != nil {
		return err
	}

	req.SetBodies(sip.NewBodyPart(mcpttinfo.ContentType, b))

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
