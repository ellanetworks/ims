package emergency

import (
	"encoding/xml"
	"strconv"
	"strings"
	"time"

	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/pidf"
	"github.com/ellanetworks/ims/sip/xmltree"
)

const (
	geoprivNS      = "urn:ietf:params:xml:ns:pidf:geopriv10"
	gmlNS          = "http://www.opengis.net/gml"
	shapesNS       = "http://www.opengis.net/pidflo/1.0"
	confidenceNS   = "urn:ietf:params:xml:ns:geopriv:conf"
	civicNS        = "urn:ietf:params:xml:ns:pidf:geopriv10:civicAddr"
	callDataNS     = "urn:ietf:params:xml:ns:EmergencyCallData"
	providerInfoNS = "urn:ietf:params:xml:ns:EmergencyCallData:ProviderInfo"
	serviceInfoNS  = "urn:ietf:params:xml:ns:EmergencyCallData:ServiceInfo"

	ProviderInfoType = "application/EmergencyCallData.ProviderInfo+xml"
	ServiceInfoType  = "application/EmergencyCallData.ServiceInfo+xml"

	ProviderInfoPurpose = "EmergencyCallData.ProviderInfo"
	ServiceInfoPurpose  = "EmergencyCallData.ServiceInfo"

	serviceType     = "wireless"
	serviceMobility = "Mobile"

	wgs84  = "urn:ogc:def:crs:EPSG::4326"
	metres = "urn:ogc:def:uom:EPSG::9001"

	methodCell = "Cell"

	typeOfProvider = "Telecom Provider"

	networkProvided = "network-provided"
	cellIDParam     = "utran-cell-id-3gpp"

	locationConfidence = "90"
)

type CellReport struct {
	Cell    settings.Cell
	Network bool
}

// TS 24.229 clause 5.11.2
// TS 24.229 clause 7.2A.4.3
func ReportedCell(h sip.Header) (CellReport, bool) {
	var ue *CellReport

	for _, v := range h.Values("P-Access-Network-Info") {
		c, network, ok := parseCell(v)

		switch {
		case !ok:
		case network:
			return CellReport{Cell: c, Network: true}, true
		case ue == nil:
			ue = &CellReport{Cell: c}
		}
	}

	if ue == nil {
		return CellReport{}, false
	}

	return *ue, true
}

// TS 24.229 clause 7.2A.4.3
// TS 23.003 clause 19.6
// TS 23.003 clause 19.6A
func parseCell(v string) (settings.Cell, bool, bool) {
	access, rest, _ := strings.Cut(v, ";")
	access = strings.ToUpper(strings.TrimSpace(access))

	params, err := sip.ParseParams(rest)
	if err != nil {
		return settings.Cell{}, false, false
	}

	id, ok := params.Get(cellIDParam)
	if !ok {
		return settings.Cell{}, false, false
	}

	var (
		rat    settings.RAT
		layout [][2]int
	)

	switch {
	case strings.HasPrefix(access, "3GPP-E-UTRAN"):
		rat, layout = settings.RATEUTRA, [][2]int{{2, 4}, {3, 4}, {2, 6}, {3, 6}}
	case strings.HasPrefix(access, "3GPP-NR"):
		rat, layout = settings.RATNR, [][2]int{{2, 6}, {3, 6}}
	default:
		return settings.Cell{}, false, false
	}

	cellDigits := 7
	if rat == settings.RATNR {
		cellDigits = 9
	}

	id = strings.ToUpper(id)

	for _, l := range layout {
		mnc, tac := l[0], l[1]
		if len(id) != 3+mnc+tac+cellDigits {
			continue
		}

		c := settings.Cell{
			RAT: rat, PLMN: settings.PLMN{MCC: id[:3], MNC: id[3 : 3+mnc]}, Identity: id[3+mnc+tac:],
		}
		if c.Validate("cell") != nil || !hex(id[3+mnc:3+mnc+tac]) {
			return settings.Cell{}, false, false
		}

		return c, params.Has(networkProvided), true
	}

	return settings.Cell{}, false, false
}

func hex(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return (r < '0' || r > '9') && (r < 'A' || r > 'F') })
}

type NetworkLocation struct {
	Entity    string
	Reference string
	Location  settings.CellLocation
	Provider  settings.ProviderInfo
	At        time.Time
}

// RFC 4119 section 2.2
// RFC 4119 section 6.1
// RFC 5491 section 3
// RFC 5491 section 5.2.3
// RFC 7459 section 4.1
// RFC 7459 section 4.2
// RFC 7852 section 6.3
// RFC 6881 section 6.9
func (n NetworkLocation) Encode() ([]byte, error) {
	l := n.Location

	info := xmltree.New(geoprivNS, "location-info",
		el(shapesNS, "Circle", attr("srsName", wgs84),
			xmltree.New(gmlNS, "pos", xmltree.Text(coordinate(l.Latitude)+" "+coordinate(l.Longitude))),
			el(shapesNS, "radius", attr("uom", metres), xmltree.Text(coordinate(l.Radius))),
		),
		el(confidenceNS, "confidence", attr("pdf", "unknown"), xmltree.Text(locationConfidence)),
	)

	if l.CivicValidatedAt != nil && !l.Civic.Empty() {
		info.Children = append(info.Children, civic(l.Civic))
	}

	geopriv := xmltree.New(geoprivNS, "geopriv",
		info,
		xmltree.New(geoprivNS, "usage-rules"),
		xmltree.New(geoprivNS, "method", xmltree.Text(methodCell)),
		providedBy(n.Provider, n.Reference),
	)

	at := n.At.UTC()

	return pidf.Encode(pidf.Presence{
		Entity: n.Entity,
		Tuples: []pidf.Tuple{{ID: "cell", Status: pidf.Status{Other: []*xmltree.Element{geopriv}}, Timestamp: &at}},
	})
}

// RFC 5139 section 4
func civic(c settings.CivicAddress) *xmltree.Element {
	e := xmltree.New(civicNS, "civicAddress")

	for _, f := range []struct{ name, value string }{
		{"country", c.Country},
		{"A1", c.A1},
		{"A3", c.A3},
		{"RD", c.RD},
		{"HNO", c.HNO},
		{"FLR", c.FLR},
		{"PC", c.PC},
		{"BLD", c.BLD},
		{"UNIT", c.UNIT},
		{"ROOM", c.ROOM},
	} {
		if f.value != "" {
			e.Children = append(e.Children, xmltree.New(civicNS, f.name, xmltree.Text(f.value)))
		}
	}

	return e
}

// RFC 7852 section 4.1
// RFC 7852 section 6.3
func providedBy(p settings.ProviderInfo, reference string) *xmltree.Element {
	return xmltree.New(geoprivNS, "provided-by",
		xmltree.New(callDataNS, "EmergencyCallDataValue", ProviderInfo(p, reference)))
}

// RFC 7852 section 4.1
func ProviderInfo(p settings.ProviderInfo, reference string) *xmltree.Element {
	e := xmltree.New(providerInfoNS, "EmergencyCallData.ProviderInfo",
		xmltree.New(providerInfoNS, "DataProviderReference", xmltree.Text(reference)),
		xmltree.New(providerInfoNS, "DataProviderString", xmltree.Text(p.Name)),
		xmltree.New(providerInfoNS, "ProviderID", xmltree.Text(p.ID)),
		xmltree.New(providerInfoNS, "ProviderIDSeries", xmltree.Text(string(p.IDSeries))),
		xmltree.New(providerInfoNS, "TypeOfProvider", xmltree.Text(typeOfProvider)),
		xmltree.New(providerInfoNS, "ContactURI", xmltree.Text(p.Contact)),
	)

	for _, l := range p.Languages {
		e.Children = append(e.Children, xmltree.New(providerInfoNS, "Language", xmltree.Text(l)))
	}

	return e
}

// RFC 7852 section 4.2
// RFC 7852 section 4.2.1
// RFC 7852 section 4.2.2
// RFC 7852 section 4.2.3
func ServiceInfo(reference string) *xmltree.Element {
	return xmltree.New(serviceInfoNS, "EmergencyCallData.ServiceInfo",
		xmltree.New(serviceInfoNS, "DataProviderReference", xmltree.Text(reference)),
		xmltree.New(serviceInfoNS, "ServiceType", xmltree.Text(serviceType)),
		xmltree.New(serviceInfoNS, "ServiceMobility", xmltree.Text(serviceMobility)),
	)
}

// RFC 7852 section 6.1
// RFC 7852 section 6.4
func Part(contentType string, body []byte, id string) sip.BodyPart {
	p := sip.NewBodyPart(contentType, body)
	p.SetContentID(id)
	p.Header.Set("Content-Disposition", "by-reference;handling=optional")

	return p
}

func coordinate(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func el(space, local string, a xml.Attr, children ...xmltree.Node) *xmltree.Element {
	e := xmltree.New(space, local, children...)
	e.Attr = []xml.Attr{a}

	return e
}

func attr(name, value string) xml.Attr {
	return xml.Attr{Name: xml.Name{Local: name}, Value: value}
}
