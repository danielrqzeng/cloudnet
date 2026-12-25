package mgr

import (
	"context"
	"errors"
	"net/http"
	"sort"

	"github.com/danielrqzeng/cloudnet/internal/controlproto"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// controlEmbedTopology returns a sanitized projection of the online topology.
// The projection never carries network addresses, service/access, or Inner.
func (s *Server) controlEmbedTopology(ctx context.Context, clientVersion string) (*model.EmbedTopologySnapshot, error) {
	full, err := s.controlTopology(ctx, clientVersion)
	if err != nil || full == nil {
		return nil, err
	}
	out := &model.EmbedTopologySnapshot{
		Version: full.Version,
		Nodes:   make([]model.EmbedTopologyNode, 0, len(full.Nodes)),
		Edges:   make([]model.EmbedTopologyEdge, 0, len(full.Edges)),
	}
	for _, n := range full.Nodes {
		out.Nodes = append(out.Nodes, model.EmbedTopologyNode{
			NodeID: n.Index, Name: n.ID, Type: n.Type, Region: n.Region, Online: true,
		})
	}
	for _, e := range full.Edges {
		out.Edges = append(out.Edges, model.EmbedTopologyEdge{
			From: e.From, To: e.To, RTTms: e.RTTms, Loss: e.Loss,
			Jitter: e.Jitter, Cost: e.Cost, Updated: e.Updated,
		})
	}
	return out, nil
}

// embedList returns all registered embed nodes (including offline ones) and
// the sanitized online topology.
func (s *Server) embedList(ctx context.Context) (*model.EmbedList, error) {
	if s.control == nil {
		return nil, errors.New("control store not configured")
	}
	all, err := s.control.Nodes(ctx)
	if err != nil {
		return nil, err
	}
	presence := s.controlPresence(ctx)
	out := &model.EmbedList{
		Embeds: make([]model.EmbedInfo, 0),
	}
	for _, n := range all {
		reg := n.Registration
		if reg.Type != types.NodeTypeEmbed {
			continue
		}
		_ = reg.NormalizeCatalog()
		out.Embeds = append(out.Embeds, model.EmbedInfo{
			NodeID: reg.Index, Name: reg.ID, Description: reg.Description,
			Region: reg.Region, Online: presence[reg.Index], TagList: reg.TagList,
		})
	}
	sort.Slice(out.Embeds, func(i, j int) bool { return out.Embeds[i].NodeID < out.Embeds[j].NodeID })
	topology, err := s.controlEmbedTopology(ctx, "")
	if err != nil {
		return nil, err
	}
	if topology != nil {
		out.Topology = *topology
	}
	return out, nil
}

func (s *Server) embedsList(w http.ResponseWriter, r *http.Request) {
	var req struct{}
	if !s.readAPI(w, r, &req) {
		return
	}
	out, err := s.embedList(r.Context())
	if err != nil {
		s.apiError(w, r, http.StatusServiceUnavailable, err.Error())
		return
	}
	s.apiData(w, r, out)
}

func (s *Server) proxyPeers(w http.ResponseWriter, r *http.Request) {
	node := controlNode(r)
	if node.Registration.Type != types.NodeTypeProxy {
		s.apiError(w, r, http.StatusForbidden, "proxy node token required")
		return
	}
	var req struct{}
	if !s.readAPI(w, r, &req) {
		return
	}
	full, err := s.controlTopology(r.Context(), "")
	if err != nil {
		s.apiError(w, r, http.StatusServiceUnavailable, err.Error())
		return
	}
	out := controlproto.ProxyPeersResponse{Nodes: make([]model.NodeRegistration, 0)}
	if full != nil {
		for _, n := range full.Nodes {
			if n.Type != types.NodeTypeProxy {
				continue
			}
			out.Nodes = append(out.Nodes, model.NodeRegistration{
				ID: n.ID, Index: n.Index, Type: n.Type, Region: n.Region,
				ExternalIP: n.ExternalIP, InternalIP: n.InternalIP,
				Inner: n.Inner, Access: append([]types.AccessCapability(nil), n.Access...),
			})
		}
	}
	s.apiData(w, r, out)
}
