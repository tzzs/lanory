package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/lanory/lanory/internal/model"
)

// Snapshots are a versioned exchange format, not a database backup. Never
// serialize device metadata, raw observations, probe targets or configuration.
type snapshot struct {
	Format      string         `json:"format"`
	GeneratedAt time.Time      `json:"generated_at"`
	Demo        bool           `json:"demo"`
	Nodes       []snapshotNode `json:"nodes"`
	Edges       []snapshotEdge `json:"edges"`
}

type snapshotNode struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Address string            `json:"address,omitempty"`
	State   model.DeviceState `json:"state"`
}

type snapshotEdge struct {
	Source     string                `json:"source"`
	Target     string                `json:"target"`
	Kind       model.EdgeType        `json:"kind"`
	Evidence   model.DiscoverySource `json:"evidence"`
	Confidence float64               `json:"confidence"`
	Status     model.EdgeStatus      `json:"status"`
	Unverified bool                  `json:"unverified"`
	SourcePort string                `json:"source_port,omitempty"`
	TargetPort string                `json:"target_port,omitempty"`
	Observed   time.Time             `json:"observed_at"`
}

const snapshotFormat = "lanory.topology/v1"

func (a *App) registerSnapshotRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/topology/export", a.exportSnapshot)
	mux.HandleFunc("POST /api/v1/topology/import", a.previewSnapshot)
	mux.HandleFunc("GET /api/v1/topology/agents", a.listAgents)
	mux.HandleFunc("GET /api/v1/topology/agents/{name}", a.readAgent)
	mux.HandleFunc("DELETE /api/v1/topology/agents/{name}", a.deleteAgent)
}

// ExportSnapshot constructs a portable graph using only local observations.
func (a *App) ExportSnapshot() ([]byte, error) {
	graph, err := a.topo.Build()
	if err != nil {
		return nil, err
	}
	if graph == nil {
		return nil, errors.New("topology unavailable")
	}
	s := snapshot{Format: snapshotFormat, GeneratedAt: graph.GeneratedAt, Demo: a.demo.Enabled(), Nodes: []snapshotNode{}, Edges: []snapshotEdge{}}
	for _, n := range graph.Nodes {
		name := n.ID
		address := n.PrimaryIP
		if d := n.Device; d != nil {
			if d.Name != "" {
				name = d.Name
			} else if d.Hostname != "" {
				name = d.Hostname
			}
			if address == "" {
				address = d.PrimaryIPv4
			}
			if address == "" {
				address = d.PrimaryIPv6
			}
		}
		s.Nodes = append(s.Nodes, snapshotNode{n.ID, name, address, n.State})
	}
	for _, e := range graph.Edges {
		s.Edges = append(s.Edges, snapshotEdge{
			Source: e.SourceID, Target: e.TargetID, Kind: e.EdgeType, Evidence: e.DiscoverySource, Confidence: e.Confidence,
			Status: e.Status, Unverified: e.Unverified, SourcePort: e.SourceInterfaceID, TargetPort: e.TargetInterfaceID, Observed: e.LastObserved,
		})
	}
	if !s.valid() {
		return nil, errors.New("graph exceeds snapshot constraints")
	}
	data, err := json.Marshal(s)
	if len(data) > maxBodyBytes {
		return nil, errBodyTooLarge
	}
	return data, err
}

func validSnapshotText(s string) bool {
	return len(s) <= 512 && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (s snapshot) valid() bool {
	if s.Format != snapshotFormat || s.GeneratedAt.IsZero() || s.Nodes == nil || s.Edges == nil || len(s.Nodes) > 2048 || len(s.Edges) > 4096 {
		return false
	}
	seen := map[string]bool{}
	for _, n := range s.Nodes {
		if strings.TrimSpace(n.ID) == "" || seen[n.ID] || !validSnapshotText(n.ID) || !validSnapshotText(n.Name) || !validSnapshotText(n.Address) || !validSnapshotText(string(n.State)) {
			return false
		}
		seen[n.ID] = true
	}
	for _, e := range s.Edges {
		if e.Source == e.Target || !seen[e.Source] || !seen[e.Target] || e.Confidence < 0 || e.Confidence > 1 || !validSnapshotText(string(e.Kind)) || !validSnapshotText(string(e.Evidence)) ||
			!validSnapshotText(string(e.Status)) || !validSnapshotText(e.SourcePort) || !validSnapshotText(e.TargetPort) {
			return false
		}
	}
	return true
}

func parseSnapshot(w http.ResponseWriter, r *http.Request, agent bool) []byte {
	var s snapshot
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if dec.Decode(&s) != nil || dec.Decode(new(any)) != io.EOF || !s.valid() || (agent && s.Demo) {
		badRequestField(w, "snapshot", "invalid or incompatible topology snapshot")
		return nil
	}
	data, err := json.Marshal(s)
	if err != nil || len(data) > maxBodyBytes {
		badRequestField(w, "snapshot", "snapshot too large")
		return nil
	}
	return data
}

func (a *App) exportSnapshot(w http.ResponseWriter, r *http.Request) {
	data, err := a.ExportSnapshot()
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(data))
}

func (a *App) previewSnapshot(w http.ResponseWriter, r *http.Request) {
	if data := parseSnapshot(w, r, false); data != nil {
		writeJSON(w, http.StatusOK, json.RawMessage(data))
	}
}

func (a *App) receiveSnapshot(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	key := a.agentKeys[name]
	if key == "" || !a.AuthEnabled() || a.demo.Enabled() || !bearerOK(r, key) {
		unauthorized(w, "agent unavailable or invalid credentials")
		return
	}
	data := parseSnapshot(w, r, true)
	if data == nil {
		return
	}
	if err := a.store.SaveAgentSnapshot(r.Context(), name, data); err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *App) listAgents(w http.ResponseWriter, r *http.Request) {
	if a.demoMode() || !a.AuthEnabled() {
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	if !bearerOK(r, a.AuthToken()) {
		unauthorized(w, "administrator token required")
		return
	}
	reports, err := a.store.AgentReports(r.Context())
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, reports)
}

func (a *App) readAgent(w http.ResponseWriter, r *http.Request) {
	if a.demoMode() || !a.AuthEnabled() || !bearerOK(r, a.AuthToken()) {
		forbidden(w, "administrator token required in live mode")
		return
	}
	data, err := a.store.AgentSnapshot(r.Context(), r.PathValue("name"))
	if errors.Is(err, sql.ErrNoRows) {
		notFound(w, "agent")
		return
	}
	if err != nil {
		internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, json.RawMessage(data))
}

func (a *App) deleteAgent(w http.ResponseWriter, r *http.Request) {
	if a.demoMode() || !a.AuthEnabled() || !bearerOK(r, a.AuthToken()) {
		forbidden(w, "administrator token required in live mode")
		return
	}
	if err := a.store.DeleteAgentSnapshot(r.Context(), r.PathValue("name")); err != nil {
		internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
