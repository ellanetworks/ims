package config

import (
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	validDB       = "db:\n  path: ims.db\n"
	validAPI      = "api:\n  address: 127.0.0.1\n"
	validSIP      = "sip:\n  addresses: [10.0.0.5]\n"
	validDiameter = "diameter:\n  address: 10.0.0.5\n"

	n5 = `n5:
  notify:
    address: 10.0.0.5
    port: 7778
`

	mcptt = "mcptt:\n  media:\n    address: 10.0.0.5\n"

	ibcf = "ibcf:\n  external:\n    addresses: [{address: 203.0.113.5}]\n"

	n5TLS = n5 + `  tls:
    ca: /etc/ims/tls/ca.crt
    cert: /etc/ims/tls/ims.crt
    key: /etc/ims/tls/ims.key
`
)

func withN5Key(t *testing.T, content string) (string, string) {
	t.Helper()

	key := filepath.Join(t.TempDir(), "ims.key")
	if err := os.WriteFile(key, []byte("pem"), 0o600); err != nil {
		t.Fatal(err)
	}

	return strings.ReplaceAll(content, "/etc/ims/tls/ims.key", key), key
}

func writeConfig(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "ims.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestLoad(t *testing.T) {
	tls, key := withN5Key(t, n5TLS)

	cfg, err := Load(writeConfig(t, "logging:\n  level: DEBUG\n"+
		validDB+"api:\n  address: 127.0.0.1\n  port: 8080\n"+
		"sip:\n  addresses: [10.0.0.5, \"2001:db8::5\"]\n  trusted_networks: [10.0.1.0/24]\n"+
		"pcscf:\n  port: 5062\n  ipsec:\n    server_port: 5163\n    client_ports: [5164, 5165]\n"+
		"icscf:\n  port: 5072\n"+
		"scscf:\n  port: 5082\n  as_timeout: 2s\n"+
		"diameter:\n  address: 10.0.0.5\n  port: 3869\n"+tls))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := Config{
		Logging: Logging{Level: slog.LevelDebug},
		DB:      DB{Path: "ims.db"},
		API:     API{Address: netip.MustParseAddr("127.0.0.1"), Port: 8080},
		SIP: SIP{
			Addresses:       []netip.Addr{netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("2001:db8::5")},
			TrustedNetworks: []netip.Prefix{netip.MustParsePrefix("10.0.1.0/24")},
		},
		PCSCF:    PCSCF{Port: 5062, IPsec: IPsec{ServerPort: 5163, ClientPorts: []int{5164, 5165}}},
		ICSCF:    ICSCF{Port: 5072},
		ECSCF:    ECSCF{Port: 5075},
		SCSCF:    SCSCF{Port: 5082, ASTimeout: 2 * time.Second},
		Diameter: Diameter{Address: netip.MustParseAddr("10.0.0.5"), Port: 3869},
		N5: &N5{
			Notify: N5Notify{Address: netip.MustParseAddr("10.0.0.5"), Port: 7778},
			TLS:    &TLS{CA: "/etc/ims/tls/ca.crt", Cert: "/etc/ims/tls/ims.crt", Key: key},
		},
		Encryption: Encryption{Key: EncryptionKey{Type: KeyTypeFile, File: FileKey{Path: "encryption.key"}}},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("Load = %+v, want %+v", cfg, want)
	}
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if cfg.PCSCF.Port != 5060 || cfg.ICSCF.Port != 5070 || cfg.SCSCF.Port != 5080 {
		t.Fatalf("ports = %d %d %d, want 5060 5070 5080", cfg.PCSCF.Port, cfg.ICSCF.Port, cfg.SCSCF.Port)
	}

	wantIPsec := IPsec{ServerPort: 5063, ClientPorts: []int{5064, 5065}}
	if !reflect.DeepEqual(cfg.PCSCF.IPsec, wantIPsec) {
		t.Fatalf("pcscf.ipsec = %+v, want %+v", cfg.PCSCF.IPsec, wantIPsec)
	}

	if cfg.API.Port != defaultAPIPort {
		t.Fatalf("api.port = %d, want %d", cfg.API.Port, defaultAPIPort)
	}

	if cfg.Diameter.Port != defaultDiameterPort {
		t.Fatalf("diameter.port = %d, want %d", cfg.Diameter.Port, defaultDiameterPort)
	}

	if cfg.N5 != nil || cfg.N5NotifyURI() != "" {
		t.Fatalf("n5 = %+v, want none", cfg.N5)
	}
}

func TestN5NotifyURI(t *testing.T) {
	for _, tt := range []struct {
		name, content, want string
	}{
		{"http", n5, "http://10.0.0.5:7778"},
		{"https", n5TLS, "https://10.0.0.5:7778"},
		{"IPv6", strings.Replace(n5, "address: 10.0.0.5", `address: "2001:db8::5"`, 1), "http://[2001:db8::5]:7778"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			content, _ := withN5Key(t, tt.content)

			cfg, err := Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter+content))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}

			if got := cfg.N5NotifyURI(); got != tt.want {
				t.Fatalf("notify URI = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestN5NotifyPortChosen(t *testing.T) {
	cfg, err := Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter+strings.Replace(n5, "port: 7778", "port: 0", 1)))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got := cfg.N5NotifyURIAt(41234); got != "http://10.0.0.5:41234" {
		t.Fatalf("notify URI = %q", got)
	}
}

func TestLoadMCPTT(t *testing.T) {
	cfg, err := Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter+mcptt))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := &MCPTT{
		Mode: MCPTTModeIMS, Port: 5090,
		Media: MCPTTMedia{Address: netip.MustParseAddr("10.0.0.5"), MinPort: 20000, MaxPort: 20999, ControlPort: 21000},
	}
	if !reflect.DeepEqual(cfg.MCPTT, want) {
		t.Fatalf("mcptt = %+v, want %+v", cfg.MCPTT, want)
	}

	if cfg, err = Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter)); err != nil || cfg.MCPTT != nil {
		t.Fatalf("mcptt = %+v, %v, want none", cfg.MCPTT, err)
	}
}

func TestLoadIBCF(t *testing.T) {
	cfg, err := Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter+ibcf))
	if err != nil {
		t.Fatal(err)
	}

	want := &IBCF{
		Port:     5085,
		External: IBCFExternal{Addresses: []IBCFAddress{{Address: netip.MustParseAddr("203.0.113.5")}}},
		Media:    IBCFMedia{MinPort: 10000, MaxPort: 19999},
	}
	if !reflect.DeepEqual(cfg.IBCF, want) {
		t.Errorf("IBCF = %+v, want %+v", cfg.IBCF, want)
	}

	if cfg, err = Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter)); err != nil || cfg.IBCF != nil {
		t.Errorf("without ibcf: %+v, %v", cfg.IBCF, err)
	}

	if _, err = Load(writeConfig(t, validDB+validAPI+"sip:\n  addresses: [10.0.0.5]\n"+validDiameter+
		"ibcf:\n  external:\n    addresses: [{address: 203.0.113.5}, {address: \"2001:db8::5\"}]\n")); err != nil {
		t.Errorf("an IPv4 and an IPv6 external address: %v", err)
	}
}

func TestLoadIBCFLab(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "ibcf.crt"), filepath.Join(dir, "ibcf.key")

	for _, path := range []string{cert, key} {
		if err := os.WriteFile(path, []byte("pem"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cfg, err := Load(writeConfig(t, validDB+validAPI+"sip:\n  addresses: [10.0.0.5]\n"+validDiameter+`ibcf:
  port: 5085
  external:
    addresses:
      - address: 10.208.0.2
        advertise: 104.155.128.8
    tls:
      cert: `+cert+`
      key: `+key+`
  media:
    min_port: 10000
    max_port: 10999
`))
	if err != nil {
		t.Fatal(err)
	}

	want := &IBCF{
		Port: 5085,
		External: IBCFExternal{
			Addresses: []IBCFAddress{{Address: netip.MustParseAddr("10.208.0.2"), Advertise: netip.MustParseAddr("104.155.128.8")}},
			TLS:       &IBCFTLS{Cert: cert, Key: key},
		},
		Media: IBCFMedia{MinPort: 10000, MaxPort: 10999},
	}
	if !reflect.DeepEqual(cfg.IBCF, want) {
		t.Errorf("IBCF = %+v, want %+v", cfg.IBCF, want)
	}

	if adv := cfg.IBCF.External.Advertised(); !reflect.DeepEqual(adv, map[netip.Addr]netip.Addr{
		netip.MustParseAddr("10.208.0.2"): netip.MustParseAddr("104.155.128.8"),
	}) {
		t.Errorf("Advertised() = %v", adv)
	}

	if !cfg.IBCF.External.Certificate() {
		t.Error("Certificate() = false, want true")
	}
}

func TestLoadTelemetry(t *testing.T) {
	valid := validDB + validAPI + validSIP + validDiameter

	cfg, err := Load(writeConfig(t, valid+"telemetry:\n  enabled: true\n  otlp_endpoint: collector:4317\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if want := (Telemetry{Enabled: true, OTLPEndpoint: "collector:4317"}); cfg.Telemetry != want {
		t.Fatalf("telemetry = %+v, want %+v", cfg.Telemetry, want)
	}

	if cfg, err = Load(writeConfig(t, valid)); err != nil || cfg.Telemetry != (Telemetry{}) {
		t.Fatalf("telemetry = %+v, %v, want off", cfg.Telemetry, err)
	}

	if _, err := Load(writeConfig(t, valid+"telemetry:\n  enabled: true\n")); err == nil ||
		!strings.Contains(err.Error(), "telemetry.otlp_endpoint is required") {
		t.Fatalf("Load without telemetry.otlp_endpoint = %v", err)
	}
}

func TestLoadInvalid(t *testing.T) {
	valid := validDB + validAPI + validSIP

	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{"missing db path", validAPI + validDiameter, "db.path is required"},
		{"unknown log level", "logging:\n  level: trace\n" + valid + validDiameter, `level string "trace": unknown name`},
		{"no sip addresses", validDB + validAPI + validDiameter, "sip.name or sip.addresses is required"},
		{"sip name and addresses", validDB + validAPI + "sip:\n  name: lo\n  addresses: [10.0.0.5]\n" + validDiameter, "sip.name and sip.addresses cannot both be set"},
		{"unknown sip interface", validDB + validAPI + "sip:\n  name: ims-missing0\n" + validDiameter, "sip.name ims-missing0:"},
		{"diameter name and address", valid + "diameter:\n  name: lo\n  address: 10.0.0.5\n", "diameter.name and diameter.address cannot both be set"},
		{"unknown diameter interface", valid + "diameter:\n  name: ims-missing0\n", "diameter.name ims-missing0:"},
		{"uppercase host label", valid + validDiameter + "  host_label: IMS-1\n", `diameter.host_label "IMS-1" must contain only lowercase letters, digits and hyphens`},
		{"host label with a dot", valid + validDiameter + "  host_label: ims.1\n", `diameter.host_label "ims.1" must contain only lowercase letters, digits and hyphens`},
		{"host label ending in a hyphen", valid + validDiameter + "  host_label: ims-\n", `diameter.host_label "ims-" must not start or end with a hyphen`},
		{"unspecified sip address", validDB + validAPI + "sip:\n  addresses: [0.0.0.0]\n" + validDiameter, "sip.addresses: 0.0.0.0 must be a specific address"},
		{"unspecified sip ipv6 address", validDB + validAPI + "sip:\n  addresses: [\"::\"]\n" + validDiameter, "sip.addresses: :: must be a specific address"},
		{"sip address with zone", validDB + validAPI + "sip:\n  addresses: [\"fe80::1%eth0\"]\n" + validDiameter, "sip.addresses: fe80::1%eth0 must not have a zone"},
		{"duplicate sip address", validDB + validAPI + "sip:\n  addresses: [10.0.0.5, \"::ffff:10.0.0.5\"]\n" + validDiameter, "sip.addresses: 10.0.0.5 is listed twice"},
		{"pcscf port out of range", valid + "pcscf:\n  port: 70000\n" + validDiameter, "pcscf.port 70000 is out of range"},
		{"every IPv4 address trusted", valid + "  trusted_networks: [0.0.0.0/0]\n" + validDiameter, "0.0.0.0/0 covers every address"},
		{"every IPv6 address trusted", valid + "  trusted_networks: [\"::/0\"]\n" + validDiameter, "::/0 covers every address"},
		{"every mapped IPv4 address trusted", valid + "  trusted_networks: [\"::ffff:0:0/96\"]\n" + validDiameter, "covers every address"},
		{"AS timeout past 64*T1", valid + "scscf:\n  as_timeout: 32s\n" + validDiameter, "scscf.as_timeout 32s must be positive and under 32s"},
		{"negative AS timeout", valid + "scscf:\n  as_timeout: -1s\n" + validDiameter, "scscf.as_timeout -1s must be positive and under 32s"},
		{"icscf port out of range", valid + "icscf:\n  port: -1\n" + validDiameter, "icscf.port -1 is out of range"},
		{"same ports", valid + "pcscf:\n  port: 5080\n" + validDiameter, "pcscf.port and scscf.port are both 5080"},
		{"IPsec server port on a role port", valid + "pcscf:\n  ipsec:\n    server_port: 5070\n" + validDiameter, "icscf.port and pcscf.ipsec.server_port are both 5070"},
		{"IPsec client ports equal", valid + "pcscf:\n  ipsec:\n    client_ports: [5064, 5064]\n" + validDiameter, "pcscf.ipsec.client_ports[0] and pcscf.ipsec.client_ports[1] are both 5064"},
		{"IPsec client port on the server port", valid + "pcscf:\n  ipsec:\n    client_ports: [5063, 5064]\n" + validDiameter, "pcscf.ipsec.server_port and pcscf.ipsec.client_ports[0] are both 5063"},
		{"one IPsec client port", valid + "pcscf:\n  ipsec:\n    client_ports: [5064]\n" + validDiameter, "pcscf.ipsec.client_ports must list 2 ports"},
		{"IPsec on 5061", valid + "pcscf:\n  ipsec:\n    server_port: 5061\n" + validDiameter, "pcscf.ipsec.server_port 5061 is a standard SIP port"},
		{"IPsec port out of range", valid + "pcscf:\n  ipsec:\n    client_ports: [5064, 70000]\n" + validDiameter, "pcscf.ipsec.client_ports[1] 70000 is out of range"},
		{
			"role port on the API's address",
			validDB + "api:\n  address: 10.0.0.5\n  port: 5060\n" + validSIP + validDiameter,
			"pcscf.port and api.port are both 5060 on 10.0.0.5",
		},
		{
			"role port on the API's wildcard address",
			validDB + "api:\n  address: 0.0.0.0\n  port: 5070\n" + validSIP + validDiameter,
			"icscf.port and api.port are both 5070 on 0.0.0.0",
		},
		{"missing api address", validDB + "api:\n  port: 8080\n" + validDiameter, "api.address is required"},
		{"port out of range", validDB + "api:\n  address: 127.0.0.1\n  port: 70000\n" + validDiameter, "api.port 70000 is out of range"},
		{"unknown field", valid + validDiameter + "foo: bar\n", "field foo not found"},
		{"a setting of the database", valid + "scscf:\n  name: sip:scscf.example.org:5080\n" + validDiameter, "field name not found"},
		{"the operator", valid + validDiameter + "ims:\n  mcc: \"001\"\n", "field ims not found"},
		{"the peers", valid + validDiameter + "  peers: []\n", "field peers not found"},
		{"the policy", valid + "pcscf:\n  policy:\n    rx: pcrf\n" + validDiameter, "field policy not found"},
		{"missing diameter", valid, "diameter.name or diameter.address is required"},
		{"unspecified diameter address", valid + "diameter:\n  address: 0.0.0.0\n", "diameter.address must be a specific address"},
		{"diameter port out of range", valid + "diameter:\n  address: 10.0.0.5\n  port: 70000\n", "diameter.port 70000 is out of range"},
		{"n5 tls without ca", valid + validDiameter + strings.Replace(n5TLS, "    ca: /etc/ims/tls/ca.crt\n", "", 1), "n5.tls.ca is required"},
		{"n5 tls without cert", valid + validDiameter + strings.Replace(n5TLS, "    cert: /etc/ims/tls/ims.crt\n", "", 1), "n5.tls.cert is required"},
		{"n5 tls without key", valid + validDiameter + strings.Replace(n5TLS, "    key: /etc/ims/tls/ims.key\n", "", 1), "n5.tls.key is required"},
		{"n5 without notify address", valid + validDiameter + strings.Replace(n5, "    address: 10.0.0.5\n", "", 1), "n5.notify.address is required"},
		{"n5 unspecified notify address", valid + validDiameter + strings.Replace(n5, "address: 10.0.0.5", "address: 0.0.0.0", 1), "must be a specific address"},
		{"n5 notify port out of range", valid + validDiameter + strings.Replace(n5, "port: 7778", "port: 65536", 1), "n5.notify.port 65536 is out of range"},
		{"n5 notify port on SIP", valid + validDiameter + strings.Replace(n5, "port: 7778", "port: 5060", 1), "n5.notify.port and pcscf.port are both 5060 on 10.0.0.5"},
		{"n5 notify port on Diameter", valid + validDiameter + strings.Replace(n5, "port: 7778", "port: 3868", 1), "n5.notify.port and diameter.port are both 3868"},
		{"mcptt mode", valid + validDiameter + mcptt + "  mode: proxy\n", `mcptt.mode "proxy" is neither "ims" nor "direct"`},
		{"mcptt port on a role port", valid + validDiameter + mcptt + "  port: 5080\n", "scscf.port and mcptt.port are both 5080"},
		{"mcptt without media address", valid + validDiameter + "mcptt:\n  port: 5090\n", "mcptt.media.address is required"},
		{"mcptt unspecified media address", valid + validDiameter + "mcptt:\n  media:\n    address: 0.0.0.0\n", "mcptt.media.advertise is required"},
		{"mcptt advertise of another family", valid + validDiameter + mcptt + "    advertise: \"2001:db8::5\"\n", "is not of the family"},
		{"mcptt odd min port", valid + validDiameter + mcptt + "    min_port: 20001\n", "mcptt.media.min_port 20001 is odd"},
		{"mcptt control port in the range", valid + validDiameter + mcptt + "    control_port: 20500\n", "mcptt.media.control_port 20500 is in the range"},
		{"mcptt control port on SIP", valid + validDiameter + mcptt + "    control_port: 5060\n", "mcptt.media.control_port and pcscf.port are both 5060 on 10.0.0.5"},
		{
			"mcptt media range over SIP",
			valid + validDiameter + mcptt + "    min_port: 5000\n    max_port: 5100\n",
			"pcscf.port 5060 is in the range of the legs' ports of mcptt.media on 10.0.0.5",
		},
		{"ecscf on a role port", valid + validDiameter + ibcf + "ecscf:\n  port: 5070\n", "icscf.port and ecscf.port are both 5070"},
		{"ibcf without external addresses", valid + validDiameter + "ibcf:\n  port: 5085\n", "ibcf.external.addresses needs at least one address"},
		{"ibcf unspecified external address", valid + validDiameter + "ibcf:\n  external:\n    addresses: [{address: 0.0.0.0}]\n", "ibcf.external.addresses: 0.0.0.0 must be a specific address"},
		{"ibcf external addresses of one family", valid + validDiameter + "ibcf:\n  external:\n    addresses: [{address: 203.0.113.5}, {address: 203.0.113.6}]\n", "at most one IPv4 and one IPv6 address"},
		{"ibcf removed external port", valid + validDiameter + ibcf + "    port: 5070\n", "field port not found"},
		{"ibcf removed advertised addresses", valid + validDiameter + ibcf + "    advertised_addresses: [198.51.100.5]\n", "field advertised_addresses not found"},
		{"ibcf removed keepalive", valid + validDiameter + ibcf + "  keepalive:\n    failures: 3\n", "field keepalive not found"},
		{"removed trgw", valid + validDiameter + ibcf + "trgw:\n  min_port: 30000\n", "field trgw not found"},
		{"ibcf port on a role port", valid + validDiameter + ibcf + "  port: 5070\n", "icscf.port and ibcf.port are both 5070"},
		{
			"ibcf external address on a SIP address",
			valid + validDiameter + "ibcf:\n  external:\n    addresses: [{address: 10.0.0.5}]\n",
			"ibcf.external.addresses: 10.0.0.5 is in sip.addresses",
		},
		{
			"ibcf external address in the trust domain",
			valid + "  trusted_networks: [203.0.113.0/24]\n" + validDiameter + ibcf,
			"ibcf.external.addresses: 203.0.113.5 is in sip.trusted_networks",
		},
		{
			"ibcf TLS port on the mcptt control port",
			valid + validDiameter + "mcptt:\n  media:\n    address: 203.0.113.5\n    control_port: 5061\n" + ibcf,
			"the IBCF SIP TLS port and mcptt.media.control_port are both 5061 on 203.0.113.5",
		},
		{
			"ibcf external port in the mcptt media range",
			valid + validDiameter + "mcptt:\n  media:\n    address: 203.0.113.5\n    min_port: 5000\n    max_port: 5100\n" + ibcf,
			"the IBCF SIP port 5060 is in the range of the legs' ports of mcptt.media on 203.0.113.5",
		},
		{"ibcf advertise family", valid + validDiameter + "ibcf:\n  external:\n    addresses: [{address: 203.0.113.5, advertise: \"2001:db8::5\"}]\n", "advertise 2001:db8::5 is not of the family of 203.0.113.5"},
		{"ibcf advertise unspecified", valid + validDiameter + "ibcf:\n  external:\n    addresses: [{address: 203.0.113.5, advertise: 0.0.0.0}]\n", "advertise 0.0.0.0 must be a specific address"},
		{"ibcf media odd min port", valid + validDiameter + ibcf + "  media:\n    min_port: 30001\n", "ibcf.media.min_port 30001 is odd"},
		{"ibcf media low min port", valid + validDiameter + ibcf + "  media:\n    min_port: 1000\n", "must be between 1024 and 65535"},
		{"ibcf media empty range", valid + validDiameter + ibcf + "  media:\n    min_port: 30000\n    max_port: 30000\n", "leaves no pair of ports"},
		{"ibcf media range over SIP", valid + validDiameter + ibcf + "  media:\n    min_port: 5000\n", "pcscf.port 5060 is in the range of ibcf.media ports on 10.0.0.5"},
		{"ibcf media range over the IP-SM-GW", valid + validDiameter + ibcf + "  media:\n    min_port: 5090\n  port: 5000\n", "the IP-SM-GW port 5100 is in the range of ibcf.media ports on 10.0.0.5"},
		{
			"ibcf media range over the external port",
			validDB + validAPI + "sip:\n  addresses: [10.0.0.5]\npcscf:\n  port: 5260\n  ipsec:\n    server_port: 5263\n    client_ports: [5264, 5265]\nicscf:\n  port: 5270\nscscf:\n  port: 5280\n" + validDiameter + ibcf + "  port: 5285\n  media:\n    min_port: 5000\n    max_port: 5099\n",
			"the IBCF SIP port 5060 is in the range of ibcf.media ports on 203.0.113.5",
		},
		{"ibcf media over mcptt media", valid + validDiameter + ibcf + "  media:\n    max_port: 20100\n" + mcptt, "the ranges of ibcf.media ports and mcptt.media ports overlap on 10.0.0.5"},
		{"ibcf media over the n5 notify port", valid + validDiameter + ibcf + strings.Replace(n5, "port: 7778", "port: 12000", 1), "n5.notify.port 12000 is in the range of ibcf.media ports on 10.0.0.5"},
		{"ibcf media over the api", validDB + "api:\n  address: 0.0.0.0\n  port: 12000\n" + validSIP + validDiameter + ibcf, "api.port 12000 is in the range of ibcf.media ports on 10.0.0.5"},
		{"ibcf tls cert without key", valid + validDiameter + ibcf + "    tls:\n      cert: /nonexistent.crt\n", "must both be set, or neither"},
		{"ibcf tls cert missing", valid + validDiameter + ibcf + "    tls:\n      cert: /nonexistent.crt\n      key: /nonexistent.key\n", "/nonexistent"},
		{"ibcf removed tls port", valid + validDiameter + ibcf + "    tls:\n      port: 5061\n", "field port not found"},
		{"ibcf tls port on the api", validDB + "api:\n  address: 0.0.0.0\n  port: 5061\n" + validSIP + validDiameter + ibcf, "the IBCF SIP TLS port and api.port are both 5061 on 203.0.113.5"},
		{
			"n5 notify port on the IBCF TLS port",
			valid + validDiameter + ibcf + strings.Replace(strings.Replace(n5, "port: 7778", "port: 5061", 1), "address: 10.0.0.5", "address: 203.0.113.5", 1),
			"n5.notify.port and the IBCF SIP TLS port are both 5061 on 203.0.113.5",
		},
		{"n5 notify port on the ibcf", valid + validDiameter + ibcf + strings.Replace(n5, "port: 7778", "port: 5085", 1), "n5.notify.port and ibcf.port are both 5085"},
		{"n5 notify port on mcptt", valid + validDiameter + mcptt + strings.Replace(n5, "port: 7778", "port: 5090", 1), "n5.notify.port and mcptt.port are both 5090"},
		{"sip port on the echo port", valid + "pcscf:\n  port: 5110\n" + validDiameter, "pcscf.port 5110 is the port of the echo server on 10.0.0.5"},
		{"api port in the echo media ports", validDB + "api:\n  address: 0.0.0.0\n  port: 22000\n" + validSIP + validDiameter, "api.port 22000 is in the range of the echo media ports 22000-22999 on 10.0.0.5"},
		{"mcptt media over the echo media", valid + validDiameter + mcptt + "    min_port: 21000\n    max_port: 22001\n    control_port: 23000\n", "the ranges of mcptt.media ports and the echo media ports 22000-22999 overlap on 10.0.0.5"},
		{"ibcf media over the echo port", valid + validDiameter + ibcf + "  media:\n    min_port: 5102\n    max_port: 5200\n", "the echo port 5110 is in the range of ibcf.media ports on 10.0.0.5"},
		{
			"n5 notify port on the API",
			validDB + "api:\n  address: 0.0.0.0\n  port: 7778\n" + validSIP + validDiameter + n5,
			"n5.notify.port and api.port are both 7778",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tt.content))
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Load error = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestLoadInterfaces(t *testing.T) {
	cfg, err := Load(writeConfig(t, validDB+validAPI+"sip:\n  name: lo\n"+"diameter:\n  name: lo\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	loopback := netip.MustParseAddr("127.0.0.1")

	if !slices.Contains(cfg.SIP.Addresses, loopback) {
		t.Fatalf("sip addresses = %v, want %s among them", cfg.SIP.Addresses, loopback)
	}

	if !slices.Contains(cfg.Diameter.Addrs(), loopback) {
		t.Fatalf("diameter addresses = %v, want %s among them", cfg.Diameter.Addrs(), loopback)
	}
}

func TestLoadDiameterHostLabel(t *testing.T) {
	cfg, err := Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter+"  host_label: ims-0\n"))
	if err != nil || cfg.Diameter.HostLabel != "ims-0" {
		t.Fatalf("Load = %+v, %v, want host label ims-0", cfg.Diameter, err)
	}

	t.Setenv(EnvDiameterHostLabel, "ims-1")

	cfg, err = Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter+"  host_label: ims-0\n"))
	if err != nil || cfg.Diameter.HostLabel != "ims-1" {
		t.Fatalf("Load = %+v, %v, want the label of %s", cfg.Diameter, err, EnvDiameterHostLabel)
	}

	t.Setenv(EnvDiameterHostLabel, "IMS_1")

	_, err = Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter))
	if want := EnvDiameterHostLabel + ` "IMS_1" must contain only lowercase letters, digits and hyphens`; err == nil || err.Error() != want {
		t.Fatalf("Load error = %v, want %q", err, want)
	}
}

func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Fatal("Load succeeded for a missing file")
	}
}

func TestLoadAPITLS(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")

	for _, path := range []string{cert, key} {
		if err := os.WriteFile(path, []byte("pem"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	withTLS := func(tls string) string {
		return validDB + validAPI + "  tls:\n" + tls + validSIP + validDiameter
	}

	cfg, err := Load(writeConfig(t, withTLS("    cert: "+cert+"\n    key: "+key+"\n")))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if want := (APITLS{Cert: cert, Key: key}); cfg.API.TLS == nil || *cfg.API.TLS != want {
		t.Fatalf("API.TLS = %+v, want %+v", cfg.API.TLS, want)
	}

	if cfg, err := Load(writeConfig(t, validDB+validAPI+validSIP+validDiameter)); err != nil || cfg.API.TLS != nil {
		t.Fatalf("Load without tls = %+v, %v", cfg.API.TLS, err)
	}

	for name, tls := range map[string]string{
		"cert only":     "    cert: " + cert + "\n",
		"key only":      "    key: " + key + "\n",
		"empty":         "    cert: \"\"\n",
		"missing cert":  "    cert: " + filepath.Join(dir, "absent.pem") + "\n    key: " + key + "\n",
		"missing key":   "    cert: " + cert + "\n    key: " + filepath.Join(dir, "absent.pem") + "\n",
		"unknown field": "    cert: " + cert + "\n    key: " + key + "\n    ca: " + cert + "\n",
	} {
		if _, err := Load(writeConfig(t, withTLS(tls))); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
