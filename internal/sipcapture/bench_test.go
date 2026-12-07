package sipcapture

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/sip"
)

func BenchmarkCapture(b *testing.B) {
	r := New(Config{Store: &fakeStore{}, QueueSize: 1 << 20})
	raw := []byte(register + strings.Repeat("x", 600))
	f := sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: ue}

	b.ReportAllocs()

	for b.Loop() {
		r.Capture(RolePCSCF, f, false, raw)

		if len(r.queue) == cap(r.queue) {
			b.StopTimer()

			for len(r.queue) > 0 {
				<-r.queue
			}

			b.StartTimer()
		}
	}
}

func BenchmarkInsert(b *testing.B) {
	d, err := db.Open(b.Context(), filepath.Join(b.TempDir(), "ims.db"))
	if err != nil {
		b.Fatal(err)
	}

	b.Cleanup(func() { _ = d.Close() })

	r := New(Config{Store: d})
	raw := []byte(register + strings.Repeat("x", 600))

	batch := make([]db.SIPMessage, 500)
	for i := range batch {
		m, _ := r.message(entry{role: RolePCSCF, at: time.Now(), flow: sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: ue}, raw: raw})
		batch[i] = m
	}

	b.ResetTimer()

	for b.Loop() {
		if err := d.InsertSIPMessages(b.Context(), batch); err != nil {
			b.Fatal(err)
		}
	}

	b.ReportMetric(float64(b.N*len(batch))/b.Elapsed().Seconds(), "msgs/s")
}

func BenchmarkMessage(b *testing.B) {
	r := New(Config{Store: &fakeStore{}})
	raw := []byte(register + strings.Repeat("x", 600))
	e := entry{role: RolePCSCF, at: time.Now(), flow: sip.Flow{Transport: sip.UDP, Local: pcscf, Remote: ue}, raw: raw}

	b.ReportAllocs()

	for b.Loop() {
		r.message(e)
	}
}
