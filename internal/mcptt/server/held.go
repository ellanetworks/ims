package server

import (
	"context"
	"sync"

	"github.com/ellanetworks/ims/sip"
	"github.com/ellanetworks/ims/sip/transaction"
	"github.com/ellanetworks/ims/sip/ua"
	"go.opentelemetry.io/otel/trace"
)

type held struct {
	ready chan struct{}
	once  sync.Once
	agent *ua.Agent
}

func (h *held) open(a *ua.Agent) {
	h.once.Do(func() {
		h.agent = a
		close(h.ready)
	})
}

func (h *held) wait() *ua.Agent {
	<-h.ready
	return h.agent
}

func (h *held) HandleRequest(ctx context.Context, tx *transaction.ServerTransaction, req *sip.Request) {
	if a := h.wait(); a != nil {
		a.HandleRequest(ctx, tx, req)
	}
}

func (h *held) HandleCancel(ctx context.Context, tx *transaction.ServerTransaction, cancel *sip.Request) {
	if a := h.wait(); a != nil {
		a.HandleCancel(ctx, tx, cancel)
	}
}

func (h *held) HandleAck(ctx context.Context, ack *sip.Request) {
	if a := h.wait(); a != nil {
		a.HandleAck(ctx, ack)
	}
}

func (h *held) HandleTransactionError(ctx context.Context, tx *transaction.ServerTransaction, err error) {
	if a := h.wait(); a != nil {
		a.HandleTransactionError(ctx, tx, err)
	}
}

func (h *held) spanLinks(next func(*sip.Request) []trace.SpanContext) func(*sip.Request) []trace.SpanContext {
	return func(req *sip.Request) []trace.SpanContext {
		var links []trace.SpanContext
		if next != nil {
			links = next(req)
		}

		select {
		case <-h.ready:
			if h.agent != nil {
				links = append(links, h.agent.SpanLinks(req)...)
			}
		default:
		}

		return links
	}
}
