package server

import (
	"context"
	"log/slog"
	"net/netip"
	"time"

	"github.com/ellanetworks/ims/internal/cluster"
	"github.com/ellanetworks/ims/internal/db"
	"github.com/ellanetworks/ims/internal/mcptt"
	mcpttserver "github.com/ellanetworks/ims/internal/mcptt/server"
	"github.com/ellanetworks/ims/sip"
)

type mcpttCluster struct {
	*mcptt.Shared

	peers *peerDirectory
	addrs []netip.Addr
}

var _ mcpttserver.Cluster = (*mcpttCluster)(nil)

// TS 24.379 clause 10.1.1.4.1.1
func (c *mcpttCluster) Route(node string) (sip.URI, bool) {
	for _, to := range c.peers.mcpttOf(node) {
		for _, a := range c.addrs {
			if a.Unmap().Is4() == to.Addr().Is4() {
				u := sip.URI{Scheme: "sip", Host: sip.FormatHost(to.Addr()), Port: to.Port()}
				u.Params.Set("lr", "")

				return u, true
			}
		}
	}

	return sip.URI{}, false
}

func (c *mcpttCluster) Peer(a netip.Addr) bool { return c.peers.peer(a) }

type mcpttSweep struct {
	database *db.DB
	node     *cluster.Node
	after    time.Duration
	logger   *slog.Logger
	expire   func(group sip.URI, until time.Time)
}

// TS 23.379 clause 7.4.2.3.2
func (w mcpttSweep) run(ctx context.Context) {
	ticker := time.NewTicker(min(max(w.after/10, 100*time.Millisecond), time.Minute))
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		if leading, _ := w.node.Leader(); leading {
			w.sweep(ctx)
		}
	}
}

// TS 24.379 clause 6.3.3.1.16
func (w mcpttSweep) sweepPriorities(ctx context.Context) {
	if w.expire == nil {
		return
	}

	ps, err := w.database.MCPTTGroupPriorities(ctx)
	if err != nil {
		return
	}

	now := time.Now()

	for _, p := range ps {
		if now.Sub(p.ExpiresAt) < w.after {
			continue
		}

		g, err := sip.ParseURI(p.Group)
		if err != nil {
			continue
		}

		w.logger.InfoContext(ctx, "expiring the MCPTT group emergency of a lost node", slog.String("group", p.Group), slog.String("node", p.NodeID))
		w.expire(g, p.ExpiresAt)
	}
}

func (w mcpttSweep) sweep(ctx context.Context) {
	w.sweepPriorities(ctx)

	calls, err := w.database.MCPTTGroupCalls(ctx)
	if err != nil || len(calls) == 0 {
		return
	}

	members, err := w.database.Members(ctx)
	if err != nil {
		return
	}

	known := map[string]bool{}
	for _, m := range members {
		known[m.NodeID] = true
	}

	done := map[string]bool{}

	for _, c := range calls {
		if done[c.NodeID] || known[c.NodeID] && !w.node.Unheard(c.NodeID, w.after) {
			continue
		}

		done[c.NodeID] = true

		n, err := w.database.ReleaseMCPTTGroupCallsOf(ctx, c.NodeID)

		switch {
		case err != nil && ctx.Err() == nil:
			w.logger.WarnContext(ctx, "MCPTT group calls of a lost node not released", slog.String("node", c.NodeID), slog.Any("error", err))
		case err == nil && n > 0:
			w.logger.InfoContext(ctx, "released the MCPTT group calls of a lost node", slog.String("node", c.NodeID), slog.Int64("calls", n))
		}
	}
}
