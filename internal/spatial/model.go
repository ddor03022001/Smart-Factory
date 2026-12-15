package spatial

import (
	"errors"
	"fmt"
	"math"
	"time"
)

// ErrInvalidMap wraps map structural validation errors.
var ErrInvalidMap = errors.New("spatial: invalid map")

// MapStatus tracks the publication lifecycle of a map version.
type MapStatus string

const (
	StatusDraft     MapStatus = "DRAFT"
	StatusPublished MapStatus = "PUBLISHED"
	StatusArchived  MapStatus = "ARCHIVED"
)

// NodeKind classifies the operational role of a graph node.
type NodeKind string

const (
	NodeTravel   NodeKind = "TRAVEL"
	NodeRackSlot NodeKind = "RACK_SLOT"
	NodeHandover NodeKind = "HANDOVER"
	NodeCharger  NodeKind = "CHARGER"
	NodeElevator NodeKind = "ELEVATOR"
)

// ZoneKind classifies a polygonal floor region.
type ZoneKind string

const (
	ZoneSafeArea   ZoneKind = "SAFE_AREA"
	ZoneNoGo       ZoneKind = "NO_GO"
	ZoneSpeedLimit ZoneKind = "SPEED_LIMIT"
)

// SubMap represents one floor or elevator shaft inside a factory map.
type SubMap struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Floor    int     `json:"floor"`
	WidthMM  float64 `json:"widthMm"`
	HeightMM float64 `json:"heightMm"`
	MapType  string  `json:"mapType,omitempty"` // "FLOOR" | "ELEVATOR" | "ASRS"
}

// Node is one logical location in the Factory World Frame (mm).
type Node struct {
	ID       string   `json:"id"`
	SubMapID string   `json:"subMapId"`
	Kind     NodeKind `json:"kind"`
	XMM      float64  `json:"xMm"`
	YMM      float64  `json:"yMm"`
	ZMM      float64  `json:"zMm,omitempty"`
	Row      int      `json:"row,omitempty"`
	Rack     int      `json:"rack,omitempty"`
	Level    int      `json:"level,omitempty"`
	PairCode string   `json:"pairCode,omitempty"` // links elevator/handover nodes across submaps
	Tags     []string `json:"tags,omitempty"`
}

// Edge connects two nodes for vehicle navigation.
type Edge struct {
	ID            string  `json:"id"`
	SubMapID      string  `json:"subMapId"`
	From          string  `json:"from"`
	To            string  `json:"to"`
	Bidirectional bool    `json:"bidirectional"`
	LengthMM      float64 `json:"lengthMm,omitempty"`
	MaxSpeedMMPS  float64 `json:"maxSpeedMmps,omitempty"`
}

// Zone defines a named polygonal region (SafeArea, No-Go, SpeedLimit).
type Zone struct {
	ID         string    `json:"id"`
	SubMapID   string    `json:"subMapId"`
	Name       string    `json:"name"`
	Kind       ZoneKind  `json:"kind"`
	SafetyZone string    `json:"safetyZone,omitempty"` // e.g. "ZONE_A" for E-Stop binding
	Polygon    []Point2D `json:"polygon"`
}

// FactoryMap is one versioned, multi-floor, multi-vendor map document.
type FactoryMap struct {
	ID          string     `json:"id"`
	Site        string     `json:"site"`
	Name        string     `json:"name"`
	Version     int        `json:"version"`
	Status      MapStatus  `json:"status"`
	SubMaps     []SubMap   `json:"subMaps"`
	Nodes       []Node     `json:"nodes"`
	Edges       []Edge     `json:"edges"`
	Zones       []Zone     `json:"zones"`
	Frames      []Frame    `json:"frames"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	PublishedAt *time.Time `json:"publishedAt,omitempty"`
}

// MapSummary is the lightweight header returned when listing versions.
type MapSummary struct {
	ID          string     `json:"id"`
	Site        string     `json:"site"`
	Name        string     `json:"name"`
	Version     int        `json:"version"`
	Status      MapStatus  `json:"status"`
	NodeCount   int        `json:"nodeCount"`
	EdgeCount   int        `json:"edgeCount"`
	ZoneCount   int        `json:"zoneCount"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	PublishedAt *time.Time `json:"publishedAt,omitempty"`
}

// Summary builds a lightweight header for m.
func (m FactoryMap) Summary() MapSummary {
	return MapSummary{
		ID: m.ID, Site: m.Site, Name: m.Name, Version: m.Version, Status: m.Status,
		NodeCount: len(m.Nodes), EdgeCount: len(m.Edges), ZoneCount: len(m.Zones),
		UpdatedAt: m.UpdatedAt, PublishedAt: m.PublishedAt,
	}
}

// Validate verifies structural integrity and non-singular Affine frames.
func (m FactoryMap) Validate() error {
	if m.Site == "" || m.Name == "" {
		return fmt.Errorf("%w: site and name are required", ErrInvalidMap)
	}
	if len(m.SubMaps) == 0 {
		return fmt.Errorf("%w: at least one subMap is required", ErrInvalidMap)
	}
	subMaps := make(map[string]struct{}, len(m.SubMaps))
	for _, sm := range m.SubMaps {
		if sm.ID == "" {
			return fmt.Errorf("%w: subMap id is required", ErrInvalidMap)
		}
		if _, dup := subMaps[sm.ID]; dup {
			return fmt.Errorf("%w: duplicate subMap id %q", ErrInvalidMap, sm.ID)
		}
		subMaps[sm.ID] = struct{}{}
	}

	nodes := make(map[string]Node, len(m.Nodes))
	for _, n := range m.Nodes {
		if n.ID == "" {
			return fmt.Errorf("%w: node id is required", ErrInvalidMap)
		}
		if _, dup := nodes[n.ID]; dup {
			return fmt.Errorf("%w: duplicate node id %q", ErrInvalidMap, n.ID)
		}
		if _, ok := subMaps[n.SubMapID]; !ok {
			return fmt.Errorf("%w: node %q references unknown subMap %q", ErrInvalidMap, n.ID, n.SubMapID)
		}
		if !validNodeKind(n.Kind) {
			return fmt.Errorf("%w: node %q has unknown kind %q", ErrInvalidMap, n.ID, n.Kind)
		}
		nodes[n.ID] = n
	}

	edges := make(map[string]struct{}, len(m.Edges))
	for _, e := range m.Edges {
		if e.ID == "" {
			return fmt.Errorf("%w: edge id is required", ErrInvalidMap)
		}
		if _, dup := edges[e.ID]; dup {
			return fmt.Errorf("%w: duplicate edge id %q", ErrInvalidMap, e.ID)
		}
		if _, ok := subMaps[e.SubMapID]; !ok {
			return fmt.Errorf("%w: edge %q references unknown subMap %q", ErrInvalidMap, e.ID, e.SubMapID)
		}
		from, okF := nodes[e.From]
		to, okT := nodes[e.To]
		if !okF || !okT {
			return fmt.Errorf("%w: edge %q connects unknown node (%q -> %q)", ErrInvalidMap, e.ID, e.From, e.To)
		}
		if e.From == e.To {
			return fmt.Errorf("%w: edge %q is a self-loop on %q", ErrInvalidMap, e.ID, e.From)
		}
		if from.SubMapID != to.SubMapID && from.Kind != NodeElevator && to.Kind != NodeElevator {
			return fmt.Errorf("%w: edge %q crosses subMaps without ELEVATOR node", ErrInvalidMap, e.ID)
		}
		edges[e.ID] = struct{}{}
	}

	zones := make(map[string]struct{}, len(m.Zones))
	for _, z := range m.Zones {
		if z.ID == "" {
			return fmt.Errorf("%w: zone id is required", ErrInvalidMap)
		}
		if _, dup := zones[z.ID]; dup {
			return fmt.Errorf("%w: duplicate zone id %q", ErrInvalidMap, z.ID)
		}
		if _, ok := subMaps[z.SubMapID]; !ok {
			return fmt.Errorf("%w: zone %q references unknown subMap %q", ErrInvalidMap, z.ID, z.SubMapID)
		}
		if len(z.Polygon) < 3 {
			return fmt.Errorf("%w: zone %q polygon needs at least 3 points", ErrInvalidMap, z.ID)
		}
		zones[z.ID] = struct{}{}
	}

	frames := make(map[string]struct{}, len(m.Frames))
	for _, f := range m.Frames {
		if f.ID == "" {
			return fmt.Errorf("%w: frame id is required", ErrInvalidMap)
		}
		if _, dup := frames[f.ID]; dup {
			return fmt.Errorf("%w: duplicate frame id %q", ErrInvalidMap, f.ID)
		}
		if _, err := f.Matrix(); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidMap, err)
		}
		frames[f.ID] = struct{}{}
	}
	return nil
}

// FrameFor selects the best matching Affine frame: exact deviceID first, then
// deviceClass, else returns an identity frame with found=false.
func (m FactoryMap) FrameFor(deviceClass, deviceID string) (Frame, bool) {
	if deviceID != "" {
		for _, f := range m.Frames {
			if f.ID == deviceID {
				return f.Normalized(), true
			}
		}
	}
	if deviceClass != "" {
		for _, f := range m.Frames {
			if f.DeviceClass == deviceClass || f.ID == deviceClass {
				return f.Normalized(), true
			}
		}
	}
	return Frame{ID: "world", ScaleX: 1, ScaleY: 1}, false
}

// ToWorld transforms a device's local coordinates (mm) into the Factory World Frame.
func (m FactoryMap) ToWorld(deviceClass, deviceID string, local Point3D) (Point3D, error) {
	f, _ := m.FrameFor(deviceClass, deviceID)
	return f.LocalToWorld(local)
}

// ZonesAt returns every zone on subMapID whose polygon contains pt.
// If kind is non-empty, only zones of that kind are returned.
func (m FactoryMap) ZonesAt(subMapID string, pt Point2D, kind ZoneKind) []Zone {
	var hits []Zone
	for _, z := range m.Zones {
		if z.SubMapID != subMapID {
			continue
		}
		if kind != "" && z.Kind != kind {
			continue
		}
		if PointInPolygon(pt, z.Polygon) {
			hits = append(hits, z)
		}
	}
	return hits
}

// NearestNode finds the closest node on subMapID within maxDistMM (<=0 means unlimited).
func (m FactoryMap) NearestNode(subMapID string, pt Point2D, maxDistMM float64) (Node, float64, bool) {
	bestDist := math.Inf(1)
	var best Node
	found := false
	for _, n := range m.Nodes {
		if n.SubMapID != subMapID {
			continue
		}
		d := math.Hypot(n.XMM-pt.X, n.YMM-pt.Y)
		if (maxDistMM <= 0 || d <= maxDistMM) && d < bestDist {
			bestDist, best, found = d, n, true
		}
	}
	return best, bestDist, found
}

func validNodeKind(k NodeKind) bool {
	switch k {
	case NodeTravel, NodeRackSlot, NodeHandover, NodeCharger, NodeElevator:
		return true
	default:
		return false
	}
}
