package echo

import (
	"slices"
	"strconv"
	"strings"
)

const evs = "EVS"

var evsBandwidths = []string{"nb", "wb", "swb", "fb"}

type span struct {
	lo, hi float64
}

func (s span) empty() bool { return s.lo > s.hi }

func intersect(a, b span) span {
	return span{max(a.lo, b.lo), min(a.hi, b.hi)}
}

type fmtpParam struct {
	name, value string
}

func parseFmtp(params string) []fmtpParam {
	var out []fmtpParam

	for _, f := range strings.Split(params, ";") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}

		name, value, _ := strings.Cut(f, "=")
		out = append(out, fmtpParam{strings.ToLower(strings.TrimSpace(name)), strings.TrimSpace(value)})
	}

	return out
}

func formatFmtp(params []fmtpParam) string {
	parts := make([]string, len(params))
	for i, p := range params {
		parts[i] = p.name
		if p.value != "" {
			parts[i] += "=" + p.value
		}
	}

	return strings.Join(parts, ";")
}

func lookup(params []fmtpParam, name string) (string, bool) {
	i := slices.IndexFunc(params, func(p fmtpParam) bool { return p.name == name })
	if i < 0 {
		return "", false
	}

	return params[i].value, true
}

type scale struct {
	parse  func(string) (float64, bool)
	format func(float64) string
}

var bitRates = scale{
	parse: func(v string) (float64, bool) {
		f, err := strconv.ParseFloat(v, 64)
		return f, err == nil && f > 0
	},
	format: func(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) },
}

var bandwidths = scale{
	parse: func(v string) (float64, bool) {
		i := slices.Index(evsBandwidths, strings.ToLower(v))
		return float64(i), i >= 0
	},
	format: func(f float64) string { return evsBandwidths[int(f)] },
}

func (sc scale) span(v string) (span, bool) {
	lo, hi, isRange := strings.Cut(v, "-")
	if !isRange {
		hi = lo
	}

	l, ok1 := sc.parse(lo)
	h, ok2 := sc.parse(hi)

	return span{l, h}, ok1 && ok2 && l <= h
}

func (sc scale) text(s span) string {
	if s.lo == s.hi {
		return sc.format(s.lo)
	}

	return sc.format(s.lo) + "-" + sc.format(s.hi)
}

// TS 26.445 clause A.3.3.1
func mirrorEVS(params string) (string, bool) {
	in := parseFmtp(params)

	var out []fmtpParam

	for _, p := range in {
		switch p.name {
		case "br", "br-send", "br-recv", "bw", "bw-send", "bw-recv", "ch-send", "ch-recv", "dtx-recv":
		default:
			out = append(out, p)
		}
	}

	for _, family := range []struct {
		name string
		sc   scale
	}{{"br", bitRates}, {"bw", bandwidths}} {
		params, ok := mirrorRange(in, family.name, family.sc)
		if !ok {
			return "", false
		}

		out = append(out, params...)
	}

	chSend, hasChSend := lookup(in, "ch-send")
	chRecv, hasChRecv := lookup(in, "ch-recv")

	switch {
	case hasChSend && hasChRecv && chSend != chRecv:
		return "", false
	case hasChSend:
		out = append(out, fmtpParam{"ch-recv", chSend})
	}

	if hasChRecv {
		out = append(out, fmtpParam{"ch-send", chRecv})
	}

	if v, ok := lookup(in, "dtx-recv"); ok {
		out = append(out, fmtpParam{"dtx-recv", v})
	}

	return formatFmtp(out), true
}

// TS 26.445 clause A.3.3.1
func mirrorRange(in []fmtpParam, name string, sc scale) ([]fmtpParam, bool) {
	both, hasBoth := lookup(in, name)
	send, hasSend := lookup(in, name+"-send")
	recv, hasRecv := lookup(in, name+"-recv")

	if !hasBoth && !hasSend && !hasRecv {
		return nil, true
	}

	all := span{0, 1e9}
	sends, recvs := all, all

	if hasBoth {
		s, ok := sc.span(both)
		if !ok {
			return nil, false
		}

		sends, recvs = s, s
	}

	if hasSend {
		s, ok := sc.span(send)
		if !ok {
			return nil, false
		}

		sends = s
	}

	if hasRecv {
		s, ok := sc.span(recv)
		if !ok {
			return nil, false
		}

		recvs = s
	}

	mirrored := intersect(sends, recvs)
	if mirrored.empty() {
		return nil, false
	}

	value := sc.text(mirrored)

	var out []fmtpParam

	if hasBoth {
		out = append(out, fmtpParam{name, value})
	}

	if hasSend {
		out = append(out, fmtpParam{name + "-recv", value})
	}

	if hasRecv {
		out = append(out, fmtpParam{name + "-send", value})
	}

	return out, true
}
