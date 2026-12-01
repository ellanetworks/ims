package rxpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/ellanetworks/core/diameter"
	"github.com/ellanetworks/core/diameter/rx"
	"github.com/ellanetworks/core/diameter/tgpp"
	"github.com/ellanetworks/ims/internal/policy"
)

type Diameter interface {
	Identity() diameter.Identity
	NewSessionID() string
	Send(ctx context.Context, req *diameter.Message, opts ...diameter.RequestOption) (*diameter.Message, error)
}

type Config struct {
	Diameter Diameter
	Realm    func() string
}

type Backend struct {
	cfg  Config
	sink atomic.Pointer[policy.Sink]
}

var _ policy.Backend = (*Backend)(nil)

func New(cfg Config) *Backend {
	return &Backend{cfg: cfg}
}

func (b *Backend) Endpoint() string {
	return "rx"
}

func (b *Backend) NewSessionID() string {
	return b.cfg.Diameter.NewSessionID()
}

func (b *Backend) Bind(s policy.Sink) {
	if s == nil {
		b.sink.Store(nil)
		return
	}

	b.sink.Store(&s)
}

// RFC 6733 section 8.17
// RFC 6733 section 8.18
// RFC 6733 section 8.20
// TS 29.214 clause 5.4.1
type session struct {
	Class    [][]byte                       `json:"class,omitempty"`
	PCRF     string                         `json:"pcrf,omitempty"`
	Realm    string                         `json:"realm,omitempty"`
	Binding  diameter.SessionBinding        `json:"binding,omitempty"`
	Failover diameter.SessionServerFailover `json:"failover,omitempty"`
	Features rx.Features                    `json:"features,omitempty"`
}

func decodeRef(ref string) (session, error) {
	var s session

	if ref == "" {
		return s, nil
	}

	return s, json.Unmarshal([]byte(ref), &s)
}

func (s session) ref() (string, error) {
	b, err := json.Marshal(s)

	return string(b), err
}

func (s session) answered(ans *diameter.Message, a rx.AAAnswer) session {
	origin := tgpp.ParseEnvelope(ans).Origin

	if len(a.Class) > 0 || !strings.EqualFold(origin.OriginHost, s.PCRF) {
		s.Class = a.Class
	}

	s.PCRF, s.Realm = origin.OriginHost, origin.OriginRealm
	s.Binding, s.Failover = a.SessionBinding, a.SessionServerFailover

	return s
}

// RFC 6733 section 8.18
type undelivered struct {
	allow bool
	err   error
}

func (e *undelivered) Error() string {
	return "the PCRF of the session is unreachable: " + e.err.Error()
}

func (e *undelivered) Unwrap() error {
	return e.err
}

// RFC 6733 section 8.17
// RFC 6733 section 7.1.3
// RFC 6733 section 5.5.4
// RFC 6733 section 8.18
// RFC 3539 section 3.10
func (b *Backend) send(ctx context.Context, id string, s session, bound bool,
	build func(tgpp.Envelope) (*diameter.Message, error), wait bool,
) (*diameter.Message, error) {
	realm := b.cfg.Realm()
	env := tgpp.Envelope{SessionID: id, Origin: b.cfg.Diameter.Identity(), DestinationRealm: realm}

	if !bound || s.PCRF == "" {
		return b.do(ctx, env, build, wait)
	}

	ans, err := b.sendBound(ctx, env, s, build, wait)

	failure := deliveryFailure(ans, err)
	if errors.Is(err, diameter.ErrNotConnected) {
		failure = unreachable
	}

	if failure == settled || failure == pending && !s.Failover.TriesAgain() {
		return ans, err
	}

	if s.Failover.TriesAgain() {
		retried, retryErr := b.do(ctx, env, build, wait)
		if deliveryFailure(retried, retryErr) == settled {
			return retried, retryErr
		}

		if failure == pending {
			return ans, err
		}
	}

	return nil, &undelivered{allow: s.Failover.AllowsService(), err: deliveryError(ans, err)}
}

// TS 29.213 clause 7.3.5
func (b *Backend) sendBound(ctx context.Context, env tgpp.Envelope, s session,
	build func(tgpp.Envelope) (*diameter.Message, error), wait bool,
) (*diameter.Message, error) {
	configured := env.DestinationRealm
	env.DestinationHost = s.PCRF

	if s.Realm != "" {
		env.DestinationRealm = s.Realm
	}

	ans, err := b.do(ctx, env, build, wait)

	if errors.Is(err, diameter.ErrUnableToDeliver) && !strings.EqualFold(env.DestinationRealm, configured) {
		env.DestinationRealm = configured
		ans, err = b.do(ctx, env, build, wait)
	}

	return ans, err
}

func (b *Backend) do(ctx context.Context, env tgpp.Envelope, build func(tgpp.Envelope) (*diameter.Message, error),
	wait bool,
) (*diameter.Message, error) {
	req, err := build(env)
	if err != nil {
		return nil, err
	}

	var opts []diameter.RequestOption
	if !wait {
		opts = append(opts, diameter.FailFast())
	}

	return b.cfg.Diameter.Send(ctx, req, opts...)
}

type failure int

const (
	settled failure = iota
	pending
	unreachable
)

// RFC 6733 section 7.1.3
func deliveryFailure(ans *diameter.Message, err error) failure {
	switch {
	case errors.Is(err, diameter.ErrUnableToDeliver), errors.Is(err, diameter.ErrApplicationUnsupported):
		return unreachable
	case errors.Is(err, diameter.ErrNotConnected):
		return pending
	case err != nil:
		return settled
	}

	switch protocolError(ans) {
	case diameter.ResultUnableToDeliver:
		return unreachable
	case diameter.ResultTooBusy:
		return pending
	}

	return settled
}

func deliveryError(ans *diameter.Message, err error) error {
	if err != nil {
		return err
	}

	return errors.New(diameter.ResultName(protocolError(ans)))
}

func protocolError(ans *diameter.Message) uint32 {
	if ans == nil || ans.Flags&diameter.FlagError == 0 {
		return 0
	}

	a, ok := ans.Find(diameter.AVPResultCode, 0)
	if !ok {
		return 0
	}

	code, err := a.Unsigned32()
	if err != nil {
		return 0
	}

	return code
}

// TS 29.214 clause 4.4.5
// TS 29.214 clause 5.3.13
func (b *Backend) OpenSignalling(ctx context.Context, id string, s policy.Signalling, wait bool) (string, error) {
	initial := rx.RequestInitial
	signalling := rx.FlowUsageAFSignalling

	r := rx.AARequest{
		MediaComponents: []rx.MediaComponent{{
			Number:        0,
			SubComponents: []rx.MediaSubComponent{{FlowNumber: 0, FlowUsage: &signalling}},
		}},
		SpecificActions: []rx.SpecificAction{rx.ActionIndicationOfLossOfBearer, rx.ActionIndicationOfReleaseOfBearer},
		RequestType:     &initial,
	}

	framed(&r, s.UE)

	ans, err := b.send(ctx, id, session{}, false, func(env tgpp.Envelope) (*diameter.Message, error) {
		return rx.NewAARequest(env, r)
	}, wait)
	if err != nil {
		return "", classify(err)
	}

	a, err := rx.ParseAAAnswer(ans)
	if err != nil {
		return "", classify(err)
	}

	return session{}.answered(ans, a).ref()
}

// TS 29.214 clause 5.4.1
const callFeatures = rx.FeatureRel8 | rx.FeatureMCPTT

// TS 29.214 clause 5.3.13
// TS 29.214 clause 5.4.1
var callActions = []rx.SpecificAction{
	rx.ActionChargingCorrelationExchange, rx.ActionIndicationOfLossOfBearer, rx.ActionIndicationOfReleaseOfBearer,
	rx.ActionIndicationOfFailedResourcesAllocation,
}

// TS 29.214 clause 4.4.1
// TS 29.214 clause 4.4.2
// TS 29.214 clause A.3
// RFC 6733 section 8.18
func (b *Backend) Authorize(ctx context.Context, id, ref string, r policy.Request) (policy.Grant, error) {
	s, err := decodeRef(ref)
	if err != nil {
		return policy.Grant{}, err
	}

	kind := rx.RequestUpdate

	aar := rx.AARequest{
		AFApplicationIdentifier: r.Service,
		ServiceURN:              strings.TrimPrefix(r.ServiceURN, serviceURNPrefix),
		MediaComponents:         MediaComponents(r.Components),
		SubscriptionIDs:         SubscriptionIDs(r.Subscribers),
		SIPForkingIndication:    forking(r.Forking),
		RequestType:             &kind,
	}

	if r.Initial {
		kind = rx.RequestInitial
		aar.SpecificActions = callActions
		aar.Features = callFeatures
	}

	if r.Location {
		requestLocation(&aar)
	}

	if r.Identities {
		aar.AFRequestedData = rx.AFRequestedEPCLevelIdentities
	}

	framed(&aar, r.UE)

	if r.Initial {
		s = session{}
	}

	mcptt(&aar, r.MCPTT, r.Initial || s.Features&rx.FeatureMCPTT != 0)

	ans, err := b.send(ctx, id, s, !s.Binding.Has(diameter.SessionBindingReAuth), func(env tgpp.Envelope) (*diameter.Message, error) {
		return rx.NewAARequest(env, aar)
	}, false)

	var lost *undelivered
	if errors.As(err, &lost) && lost.allow {
		return unbound(s)
	}

	if err != nil {
		return policy.Grant{}, classify(err)
	}

	a, err := rx.ParseAAAnswer(ans)
	if err != nil {
		return policy.Grant{}, classify(err)
	}

	held := s.answered(ans, a)
	if r.Initial {
		held.Features = a.Features
	}

	next, err := held.ref()
	if err != nil {
		return policy.Grant{}, err
	}

	g := policy.Grant{Ref: next, Charging: AnswerCharging(a)}
	g.LocationUnsupported = r.Location && a.NetLocAccessSupport != nil && *a.NetLocAccessSupport == rx.NetLocAccessNotSupported

	if r.Identities {
		g.Identities = identities(a)
	}

	return g, nil
}

// TS 29.214 clause A.5
// TS 29.214 clause 5.3.50
// RFC 8506 section 8.50
func identities(a rx.AAAnswer) *policy.Identities {
	var ids policy.Identities

	for _, s := range a.SubscriptionIDs {
		switch s.Type {
		case rx.SubscriptionIDE164:
			ids.MSISDN = s.Data
		case rx.SubscriptionIDIMSI:
			ids.IMSI = s.Data
		}
	}

	if u := a.UserEquipmentInfo; u != nil && u.Type == rx.UserEquipmentIMEISV {
		ids.IMEI = string(u.Value)
	}

	if ids == (policy.Identities{}) {
		return nil
	}

	return &ids
}

const serviceURNPrefix = "urn:service:"

// TS 29.214 clause 4.4.6.7
// TS 29.214 clause A.10.2
// TS 29.214 clause 5.4.1
func requestLocation(aar *rx.AARequest) {
	aar.SpecificActions = append(slices.Clone(aar.SpecificActions), rx.ActionAccessNetworkInfoReport)
	aar.RequiredAccessInfo = []rx.RequiredAccessInfo{rx.RequiredUserLocation, rx.RequiredMSTimeZone}
	aar.Features |= rx.FeatureNetLoc
}

// TS 29.214 clause A.13.2
// TS 29.214 clause 5.4.1
func mcptt(r *rx.AARequest, p *policy.MCPTTPriority, supported bool) {
	if p == nil || !supported {
		return
	}

	r.MCPTTIdentifier = p.Namespace
	r.ReservationPriority = new(rx.ReservationPriority(p.Level))
}

func unbound(s session) (policy.Grant, error) {
	s.PCRF, s.Realm = "", ""

	ref, err := s.ref()
	if err != nil {
		return policy.Grant{}, err
	}

	return policy.Grant{Ref: ref}, nil
}

// TS 29.214 clause 4.4.4
// RFC 6733 section 8.18
func (b *Backend) Terminate(ctx context.Context, id, ref string, cause policy.Termination, wait bool) error {
	s, err := decodeRef(ref)
	if err != nil {
		return err
	}

	ans, err := b.send(ctx, id, s, !s.Binding.Has(diameter.SessionBindingSTR), func(env tgpp.Envelope) (*diameter.Message, error) {
		return rx.NewSessionTerminationRequest(env, rx.SessionTerminationRequest{Cause: termination(cause), Class: s.Class})
	}, wait)

	var lost *undelivered
	switch {
	case errors.As(err, &lost) && lost.allow:
		return nil
	case errors.As(err, &lost):
		return &policy.Error{Kind: policy.ErrSessionLost, Err: err}
	}

	if err == nil {
		_, err = rx.ParseSessionTerminationAnswer(ans)
	}

	if err != nil {
		return classify(err)
	}

	return nil
}

// TS 29.214 clause 4.4.6.3
func (b *Backend) ReAuth(ctx context.Context, id string, r rx.ReAuthRequest) bool {
	s := b.sink.Load()
	if s == nil {
		return false
	}

	return (*s).Notify(context.WithoutCancel(ctx), id, event(r))
}

// TS 29.214 clause 4.4.6.1
func (b *Backend) AbortSession(ctx context.Context, id string, r rx.AbortSessionRequest) (terminate func(), known bool) {
	s := b.sink.Load()
	if s == nil {
		return nil, false
	}

	return (*s).Abort(context.WithoutCancel(ctx), id, policy.Abort{Cause: r.Cause.String(), InsufficientResources: r.Cause == rx.AbortInsufficientBearerResources})
}

func framed(r *rx.AARequest, ue netip.Addr) {
	if ue.Is4() {
		r.FramedIPAddress = ue
	} else {
		r.FramedIPv6Address = ue
	}
}

// TS 29.214 clause 4.4.1
// TS 29.214 clause 4.4.4
// TS 29.214 clause 4.4.5
// TS 29.214 clause 5.5.1
func classify(err error) error {
	e := &policy.Error{Err: err}

	result, answered := tgpp.ResultOf(err)
	if answered {
		e.Result = result.String()
	}

	var (
		refused *rx.ResultError
		lost    *undelivered
	)

	switch {
	case errors.As(err, &lost):
		e.Kind = policy.ErrSessionLost
	case answered && !result.Experimental && result.Code == diameter.ResultUnknownSessionID:
		e.Kind = policy.ErrUnknownSession
	case answered && result.Experimental && result.Code == tgpp.ResultUnauthorizedNonEmergencySession:
		e.Kind = policy.ErrNonEmergency
	case errors.As(err, &refused), errors.Is(err, diameter.ErrApplicationUnsupported):
		e.Kind = policy.ErrRefused
	case errors.Is(err, rx.ErrMalformedAnswer):
		e.Kind = policy.ErrMalformed
	case errors.Is(err, diameter.ErrNotConnected), errors.Is(err, diameter.ErrUnableToDeliver):
		e.Kind = policy.ErrUnreachable
	}

	var aa *rx.AAError
	if errors.As(err, &aa) && aa.Code == tgpp.ResultRequestedServiceTemporarilyNotAuthorized && aa.RetryInterval > 0 {
		e.RetryAfter = aa.RetryInterval
	}

	e.Transient = unanswered(err)

	return e
}

// RFC 6733 section 7.1.3
// RFC 6733 section 7.1.4
// RFC 6733 section 8.4.2
func unanswered(err error) bool {
	var lost *undelivered

	if err == nil || errors.As(err, &lost) || errors.Is(err, rx.ErrMalformedAnswer) || errors.Is(err, diameter.ErrApplicationUnsupported) ||
		errors.Is(err, diameter.ErrClosed) {
		return false
	}

	r, ok := tgpp.ResultOf(err)
	if !ok {
		return true
	}

	return r.Transient() || !r.Experimental && (r.Code == diameter.ResultUnableToDeliver || r.Code == diameter.ResultTooBusy)
}

func termination(t policy.Termination) rx.TerminationCause {
	switch t {
	case policy.TerminationLogout:
		return rx.TerminationLogout
	case policy.TerminationExpired:
		return rx.TerminationAuthExpired
	case policy.TerminationBadAnswer:
		return rx.TerminationBadAnswer
	}

	return rx.TerminationAdministrative
}

func forking(f policy.Forking) rx.SIPForkingIndication {
	if f == policy.ForkingSeveralDialogues {
		return rx.ForkingSeveralDialogues
	}

	return rx.ForkingSingleDialogue
}

// TS 29.214 clause 4.4.6.2
// TS 29.214 clause 4.4.6.5
// TS 29.214 clause 4.4.6.7
// TS 29.214 clause 4.4.2
// TS 29.214 clause 5.3.48
// TS 29.212 clause 4.5.12
func event(r rx.ReAuthRequest) policy.Event {
	var e policy.Event

	for _, a := range r.SpecificActions {
		e.Kinds = append(e.Kinds, eventKind(a))
	}

	failedOnly := slices.Contains(r.SpecificActions, rx.ActionIndicationOfFailedResourcesAllocation) &&
		!slices.Contains(r.SpecificActions, rx.ActionIndicationOfLossOfBearer) &&
		!slices.Contains(r.SpecificActions, rx.ActionIndicationOfReleaseOfBearer)

	for _, f := range r.Flows {
		if failedOnly && f.MediaComponentStatus != nil && *f.MediaComponentStatus == rx.MediaComponentActive {
			continue
		}

		e.Components = append(e.Components, f.MediaComponentNumber)
	}

	if failedOnly && len(r.Flows) > 0 && len(e.Components) == 0 {
		e.Kinds = slices.DeleteFunc(e.Kinds, func(k policy.EventKind) bool { return k == policy.EventResourcesFailed })
	}

	if slices.Contains(r.SpecificActions, rx.ActionChargingCorrelationExchange) {
		e.Charging = new(charging(r.AccessNetworkChargingIdentifiers, r.AccessNetworkChargingAddress, r.AccessNetwork))
	}

	if slices.Contains(r.SpecificActions, rx.ActionAccessNetworkInfoReport) {
		loc, err := location(r.Location)
		if err != nil || loc == nil {
			e.Kinds = slices.DeleteFunc(e.Kinds, func(k policy.EventKind) bool { return k == policy.EventAccessNetworkInfo })
			if !slices.Contains(e.Kinds, policy.EventAccessNetworkInfoFailure) {
				e.Kinds = append(e.Kinds, policy.EventAccessNetworkInfoFailure)
			}
		}

		e.Location = loc
	}

	return e
}

func eventKind(a rx.SpecificAction) policy.EventKind {
	switch a {
	case rx.ActionChargingCorrelationExchange:
		return policy.EventChargingCorrelation
	case rx.ActionIndicationOfLossOfBearer:
		return policy.EventBearerLost
	case rx.ActionIndicationOfReleaseOfBearer:
		return policy.EventBearerReleased
	case rx.ActionIndicationOfFailedResourcesAllocation:
		return policy.EventResourcesFailed
	case rx.ActionAccessNetworkInfoReport:
		return policy.EventAccessNetworkInfo
	case rx.ActionIndicationOfAccessNetworkInfoReportFailure:
		return policy.EventAccessNetworkInfoFailure
	}

	return policy.EventOther
}

// TS 29.214 clause 5.3.2
// TS 29.214 clause 5.3.3
func AnswerCharging(a rx.AAAnswer) policy.Charging {
	return charging(a.AccessNetworkChargingIdentifiers, a.AccessNetworkChargingAddress, a.AccessNetwork)
}

func charging(ids []rx.AccessNetworkChargingIdentifier, addr netip.Addr, n rx.AccessNetwork) policy.Charging {
	c := policy.Charging{Address: addr}

	switch {
	case n.IPCANType == nil:
	case *n.IPCANType == rx.IPCAN3GPPEPS:
		c.Access = policy.AccessEPS
	case *n.IPCANType == rx.IPCAN3GPP5GS, *n.IPCANType == rx.IPCANNon3GPP5GS:
		c.Access = policy.Access5GS
	default:
		c.Access = policy.AccessOther
	}

	for _, id := range ids {
		cid := policy.ChargingID{Value: id.Value}

		for _, f := range id.Flows {
			cid.Flows = append(cid.Flows, policy.Flows{Component: f.MediaComponentNumber, FlowNumbers: f.FlowNumbers})
		}

		c.Identifiers = append(c.Identifiers, cid)
	}

	return c
}

// TS 29.214 clause 5.4
// RFC 4006 section 8.46
func SubscriptionIDs(subs []policy.Subscriber) []rx.SubscriptionID {
	var out []rx.SubscriptionID

	for _, s := range subs {
		t := rx.SubscriptionIDSIPURI
		if s.Kind == policy.SubscriberE164 {
			t = rx.SubscriptionIDE164
		}

		out = append(out, rx.SubscriptionID{Type: t, Data: s.ID})
	}

	return out
}

// TS 29.214 clause 5.3.7
func MediaComponents(cs []policy.MediaComponent) []rx.MediaComponent {
	if cs == nil {
		return nil
	}

	out := make([]rx.MediaComponent, 0, len(cs))

	for _, c := range cs {
		out = append(out, mediaComponent(c))
	}

	return out
}

func mediaComponent(c policy.MediaComponent) rx.MediaComponent {
	out := rx.MediaComponent{Number: c.Number, Type: new(mediaType(c.Type)), RRBandwidth: c.RR, RSBandwidth: c.RS}

	if c.Status != 0 {
		out.FlowStatus = new(flowStatus(c.Status))
	}

	if c.MaxRequestedUL != nil {
		out.MaxRequestedBandwidthUL = new(tgpp.Bandwidth(*c.MaxRequestedUL))
	}

	if c.MaxRequestedDL != nil {
		out.MaxRequestedBandwidthDL = new(tgpp.Bandwidth(*c.MaxRequestedDL))
	}

	for _, codec := range c.Codecs {
		d := rx.CodecData{Direction: rx.CodecDownlink, Kind: rx.CodecOffer, SDP: codec.SDP}

		if codec.Uplink {
			d.Direction = rx.CodecUplink
		}

		if codec.Answer {
			d.Kind = rx.CodecAnswer
		}

		out.CodecData = append(out.CodecData, d)
	}

	for _, s := range c.SubComponents {
		sub := rx.MediaSubComponent{FlowNumber: s.FlowNumber}

		for _, f := range s.Flows {
			sub.FlowDescriptions = append(sub.FlowDescriptions, flowDescription(f))
		}

		switch s.Usage {
		case policy.FlowUsageRTCP:
			sub.FlowUsage = new(rx.FlowUsageRTCP)
		case policy.FlowUsageAFSignalling:
			sub.FlowUsage = new(rx.FlowUsageAFSignalling)
		}

		out.SubComponents = append(out.SubComponents, sub)
	}

	return out
}

// TS 29.214 clause 5.3.8
func flowDescription(f policy.Flow) string {
	d := rx.FlowDescription{
		Direction: rx.FlowDirectionOut, Protocol: rx.Protocol(f.Protocol),
		Source: f.Source, Destination: f.Destination, DestinationPort: f.DestinationPort,
	}

	if f.Uplink {
		d.Direction = rx.FlowDirectionIn
	}

	return d.String()
}

func mediaType(t policy.MediaType) rx.MediaType {
	switch t {
	case policy.MediaAudio:
		return rx.MediaAudio
	case policy.MediaVideo:
		return rx.MediaVideo
	case policy.MediaData:
		return rx.MediaData
	case policy.MediaApplication:
		return rx.MediaApplication
	case policy.MediaControl:
		return rx.MediaControl
	case policy.MediaText:
		return rx.MediaText
	case policy.MediaMessage:
		return rx.MediaMessage
	}

	return rx.MediaOther
}

func flowStatus(s policy.FlowStatus) rx.FlowStatus {
	switch s {
	case policy.FlowEnabledUplink:
		return rx.FlowStatusEnabledUplink
	case policy.FlowEnabledDownlink:
		return rx.FlowStatusEnabledDownlink
	case policy.FlowDisabled:
		return rx.FlowStatusDisabled
	case policy.FlowRemoved:
		return rx.FlowStatusRemoved
	}

	return rx.FlowStatusEnabled
}
