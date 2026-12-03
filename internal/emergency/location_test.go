package emergency

import (
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/settings"
	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/pidf"
)

// TS 24.229 clause 7.2A.4.3
func TestReportedCell(t *testing.T) {
	eutra := settings.Cell{RAT: settings.RATEUTRA, PLMN: settings.PLMN{MCC: "001", MNC: "01"}, Identity: "019C501"}

	for name, tc := range map[string]struct {
		pani []string
		want CellReport
	}{
		"E-UTRAN, 2-digit MNC": {
			[]string{"3GPP-E-UTRAN;utran-cell-id-3gpp=0010100A1019c501;network-provided"}, CellReport{Cell: eutra, Network: true},
		},
		"E-UTRAN, 3-digit MNC": {
			[]string{"3GPP-E-UTRAN;utran-cell-id-3gpp=31041000A1019C501;network-provided"},
			CellReport{Cell: settings.Cell{RAT: settings.RATEUTRA, PLMN: settings.PLMN{MCC: "310", MNC: "410"}, Identity: "019C501"}, Network: true},
		},
		"E-UTRAN over 5GC": {
			[]string{"3GPP-E-UTRAN;utran-cell-id-3gpp=00101000002019C501;network-provided"}, CellReport{Cell: eutra, Network: true},
		},
		"NR": {
			[]string{"3GPP-NR;utran-cell-id-3gpp=001010000010000001A2;network-provided"},
			CellReport{Cell: settings.Cell{RAT: settings.RATNR, PLMN: settings.PLMN{MCC: "001", MNC: "01"}, Identity: "0000001A2"}, Network: true},
		},
		"UE-provided": {
			[]string{"3GPP-E-UTRAN-FDD; utran-cell-id-3gpp=0010100A1019C501"}, CellReport{Cell: eutra},
		},
		"network before UE": {
			[]string{"3GPP-NR-TDD;utran-cell-id-3gpp=001010000010000001A2", "3GPP-E-UTRAN;utran-cell-id-3gpp=0010100A1019C501;network-provided"},
			CellReport{Cell: eutra, Network: true},
		},
	} {
		var h sip.Header
		for _, v := range tc.pani {
			h.Add("P-Access-Network-Info", v)
		}

		if got, ok := ReportedCell(h); !ok || got != tc.want {
			t.Errorf("%s: ReportedCell = %+v, %t, want %+v", name, got, ok, tc.want)
		}
	}

	for name, v := range map[string]string{
		"WLAN":           "IEEE-802.11;i-wlan-node-id=ffffff",
		"no cell":        "3GPP-E-UTRAN;network-provided",
		"wrong length":   "3GPP-E-UTRAN;utran-cell-id-3gpp=00101A1019C501;network-provided",
		"not hex":        "3GPP-E-UTRAN;utran-cell-id-3gpp=0010100G1019C501;network-provided",
		"letters in MCC": "3GPP-E-UTRAN;utran-cell-id-3gpp=00A0100A1019C501;network-provided",
	} {
		var h sip.Header
		h.Add("P-Access-Network-Info", v)

		if got, ok := ReportedCell(h); ok {
			t.Errorf("%s: ReportedCell = %+v, want none", name, got)
		}
	}
}

// RFC 4119 section 2.2
// RFC 7459 section 4.2
func TestNetworkLocation(t *testing.T) {
	validated := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	loc := settings.CellLocation{
		Latitude: -33.8, Longitude: 151.25, Radius: 1500.5,
		Civic: settings.CivicAddress{Country: "AU", A1: "NSW", BLD: "Tower", FLR: "3"},
	}
	provider := settings.ProviderInfo{
		Name: "Example & Co", ID: "urn:nena:companyid:EX", IDSeries: settings.ProviderIDSeriesNENA,
		Contact: "sip:noc@example.org", Languages: []string{"en", "fr"},
	}

	for name, tc := range map[string]struct {
		validated *time.Time
		civic     bool
	}{
		"validated civic address":     {&validated, true},
		"civic address not validated": {nil, false},
	} {
		l := loc
		l.CivicValidatedAt = tc.validated

		b, err := NetworkLocation{
			Entity: "pres:ue@" + home, Reference: "r1@" + home, Location: l, Provider: provider,
			At: time.Date(2026, 12, 1, 10, 0, 0, 0, time.FixedZone("EST", -5*3600)),
		}.Encode()
		if err != nil {
			t.Fatalf("%s: Encode: %v", name, err)
		}

		if _, err := pidf.Decode(b); err != nil {
			t.Fatalf("%s: the PIDF-LO is not a PIDF document: %v\n%s", name, err, b)
		}

		doc := string(b)
		for _, want := range []string{
			`srsName="urn:ogc:def:crs:EPSG::4326"`, ">-33.8 151.25</", `uom="urn:ogc:def:uom:EPSG::9001">1500.5<`,
			`pdf="unknown">90<`, "<method>Cell</method>", "<usage-rules/>", ">r1@" + home + "<", ">Example &amp; Co<",
			">urn:nena:companyid:EX<", ">NENA<", ">Telecom Provider<", ">sip:noc@example.org<", ">en<", ">fr<",
			"<timestamp>2026-12-01T15:00:00Z</timestamp>",
		} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s: PIDF-LO lacks %s:\n%s", name, want, doc)
			}
		}

		if got := strings.Contains(doc, "<FLR>3</FLR>"); got != tc.civic {
			t.Errorf("%s: civic address present = %t, want %t", name, got, tc.civic)
		}
	}
}
