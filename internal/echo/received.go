package echo

import (
	"encoding/binary"
	"time"
)

type received struct {
	started bool
	ssrc    uint32

	baseSeq uint16
	maxSeq  uint16
	cycles  uint32
	count   uint32

	expectedPrior uint32
	countPrior    uint32

	epoch   time.Time
	transit int32
	jitter  float64

	sr   uint32
	srAt time.Time
}

// RFC 3550 section A.1
// RFC 3550 section A.8
func (r *received) update(ssrc uint32, seq uint16, ts uint32, now time.Time, clockRate uint32) {
	if !r.started {
		*r = received{started: true, ssrc: ssrc, baseSeq: seq, maxSeq: seq, epoch: now, sr: r.sr, srAt: r.srAt}
	} else {
		delta := seq - r.maxSeq

		switch {
		case delta == 0:
		case delta < 1<<15:
			if seq < r.maxSeq {
				r.cycles += 1 << 16
			}

			r.maxSeq = seq
		}
	}

	r.count++

	if clockRate == 0 {
		return
	}

	elapsed := now.Sub(r.epoch)
	arrival := uint32(elapsed/time.Second)*clockRate + uint32(uint64(elapsed%time.Second)*uint64(clockRate)/uint64(time.Second))
	transit := int32(arrival - ts)

	if r.count > 1 {
		d := float64(transit - r.transit)
		if d < 0 {
			d = -d
		}

		r.jitter += (d - r.jitter) / 16
	}

	r.transit = transit
}

// RFC 3550 section 6.4.1
func (r *received) lastSR(middle uint32, now time.Time) {
	r.sr, r.srAt = middle, now
}

// RFC 3550 section 6.4.1
// RFC 3550 section A.3
func (r *received) block(now time.Time) []byte {
	extended := r.cycles + uint32(r.maxSeq)
	expected := extended - uint32(r.baseSeq) + 1
	lost := int64(expected) - int64(r.count)

	lost = max(min(lost, 0x7fffff), -0x800000)

	expectedInterval := expected - r.expectedPrior
	countInterval := r.count - r.countPrior
	r.expectedPrior, r.countPrior = expected, r.count

	var fraction uint8
	if lostInterval := int64(expectedInterval) - int64(countInterval); expectedInterval != 0 && lostInterval > 0 {
		fraction = uint8((lostInterval << 8) / int64(expectedInterval))
	}

	var dlsr uint32
	if !r.srAt.IsZero() {
		dlsr = uint32(now.Sub(r.srAt).Seconds() * 65536)
	}

	b := binary.BigEndian.AppendUint32(nil, r.ssrc)
	b = binary.BigEndian.AppendUint32(b, uint32(fraction)<<24|uint32(lost)&0xffffff)
	b = binary.BigEndian.AppendUint32(b, extended)
	b = binary.BigEndian.AppendUint32(b, uint32(r.jitter))
	b = binary.BigEndian.AppendUint32(b, r.sr)

	return binary.BigEndian.AppendUint32(b, dlsr)
}
