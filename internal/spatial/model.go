package spatial

import (
	"errors"
	"fmt"
	"math"
	"time"
)

var (
	// ErrInvalidMap wraps map structural validation errors.
	ErrInvalidMap = errors.New("spatial: invalid map")
	// ErrFrameNotFound is returned when no enabled layer defines an affine frame for (device/layer, floor).
	ErrFrameNotFound = errors.New("spatial: affine frame not found")
)

// MapStatus tracks the publication lifecycle of a map version.
type MapStatus string

const (
	StatusDraft     MapStatus = "DRAFT"
	StatusPublished MapStatus = "PUBLISHED"
	StatusArchived  MapStatus = "ARCHIVED"
)

// ZoneKind classifies a polygonal floor region.
type ZoneKind string

const (
	ZoneSafeArea   ZoneKind = "SAFE_AREA"
	ZoneNoGo       ZoneKind = "NO_GO"
	ZoneSpeedLimit ZoneKind = "SPEED_LIMIT"
)

// ---- TIER 1: Site Master Map (minimal: warehouse placements in Site World Frame) ----

// WarehousePlacement positions one globally-unique warehouse inside the Site World Frame (mm).
type WarehousePlacement struct {
	WarehouseID string  `json:"warehouseId"`
	Name        string  `json:"name"`
	OriginWorld Point3D `json:"originWorld"`
	RotDeg      float64 `json:"rotDeg"`
}

// WarehouseToSite transforms a point in Warehouse Frame (mm) into Site World Frame (mm).
func (p WarehousePlacement) WarehouseToSite(pt Point3D) Point3D {
	m := RigidMatrix(p.OriginWorld.X, p.OriginWorld.Y, p.RotDeg)
	w := m.Apply(Point2D{X: pt.X, Y: pt.Y})
	return Point3D{X: w.X, Y: w.Y, Z: pt.Z + p.OriginWorld.Z}
}

// SiteToWarehouse transforms a Site World Frame point (mm) back into Warehouse Frame (mm).
func (p WarehousePlacement) SiteToWarehouse(pt Point3D) Point3D {
	m := RigidMatrix(p.OriginWorld.X, p.OriginWorld.Y, p.RotDeg)
	inv, _ := m.Invert() // rigid rotation always has det = 1
	l := inv.Apply(Point2D{X: pt.X, Y: pt.Y})
	return Point3D{X: l.X, Y: l.Y, Z: pt.Z - p.OriginWorld.Z}
}

// SiteMap is the Tier-1 factory map version placing warehouses in one common Site World Frame (mm).
type SiteMap struct {
	ID          string               `json:"id"`
	SiteID      string               `json:"siteId"`
	Name        string               `json:"name"`
	Version     int                  `json:"version"`
	Status      MapStatus            `json:"status"`
	Warehouses  []WarehousePlacement `json:"warehouses"`
	CreatedAt   time.Time            `json:"createdAt"`
	UpdatedAt   time.Time            `json:"updatedAt"`
	PublishedAt *time.Time           `json:"publishedAt,omitempty"`
}

// SiteMapSummary is the lightweight header for listing SiteMap versions.
type SiteMapSummary struct {
	ID             string     `json:"id"`
	SiteID         string     `json:"siteId"`
	Name           string     `json:"name"`
	Version        int        `json:"version"`
	Status         MapStatus  `json:"status"`
	WarehouseCount int        `json:"warehouseCount"`
	UpdatedAt      time.Time  `json:"updatedAt"`
	PublishedAt    *time.Time `json:"publishedAt,omitempty"`
}

// Summary builds a lightweight header for s.
func (s SiteMap) Summary() SiteMapSummary {
	return SiteMapSummary{
		ID: s.ID, SiteID: s.SiteID, Name: s.Name, Version: s.Version, Status: s.Status,
		WarehouseCount: len(s.Warehouses), UpdatedAt: s.UpdatedAt, PublishedAt: s.PublishedAt,
	}
}

// PlacementFor returns the placement of warehouseID on s.
func (s SiteMap) PlacementFor(warehouseID string) (WarehousePlacement, bool) {
	for _, w := range s.Warehouses {
		if w.WarehouseID == warehouseID {
			return w, true
		}
	}
	return WarehousePlacement{}, false
}

// Validate checks required metadata and unique warehouseIds.
func (s SiteMap) Validate() error {
	if s.SiteID == "" || s.Name == "" {
		return fmt.Errorf("%w: siteId and name are required", ErrInvalidMap)
	}
	seen := make(map[string]struct{}, len(s.Warehouses))
	for _, w := range s.Warehouses {
		if w.WarehouseID == "" {
			return fmt.Errorf("%w: warehouseId is required", ErrInvalidMap)
		}
		if _, dup := seen[w.WarehouseID]; dup {
			return fmt.Errorf("%w: duplicate warehouseId %q", ErrInvalidMap, w.WarehouseID)
		}
		if math.IsNaN(w.RotDeg) || math.IsInf(w.RotDeg, 0) {
			return fmt.Errorf("%w: invalid rotDeg on warehouse %q", ErrInvalidMap, w.WarehouseID)
		}
		seen[w.WarehouseID] = struct{}{}
	}
	return nil
}

// ---- TIER 2: Warehouse Physical Map (Warehouse Frame, shared across all vendors) ----

// LocationKind classifies a physical shared location inside a warehouse.
type LocationKind string

const (
	LocRackSlot     LocationKind = "RACK_SLOT"
	LocHandover     LocationKind = "HANDOVER"
	LocWorkstation  LocationKind = "WORKSTATION"
	LocCharger      LocationKind = "CHARGER"
	LocDoor         LocationKind = "DOOR"
	LocElevatorDoor LocationKind = "ELEVATOR_DOOR"
	LocBuffer       LocationKind = "BUFFER"
)

// Dimensions3D defines the static physical envelope of a location (mm).
type Dimensions3D struct {
	LengthMM float64 `json:"lengthMm"`
	WidthMM  float64 `json:"widthMm"`
	HeightMM float64 `json:"heightMm"`
}

// Floor is one physical floor level inside a warehouse (Warehouse Frame).
type Floor struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Floor        int      `json:"floor"`
	ZMM          float64  `json:"zMm"`
	WidthMM      float64  `json:"widthMm"`
	HeightMM     float64  `json:"heightMm"`
	OriginOffset *Point2D `json:"originOffset,omitempty"`
	RotDeg       float64  `json:"rotDeg,omitempty"`
}

// FloorToWarehouse transforms a floor-frame 3D point (mm) into Warehouse Frame (mm).
func (f Floor) FloorToWarehouse(pt Point3D) Point3D {
	var ox, oy float64
	if f.OriginOffset != nil {
		ox, oy = f.OriginOffset.X, f.OriginOffset.Y
	}
	m := RigidMatrix(ox, oy, f.RotDeg)
	w := m.Apply(Point2D{X: pt.X, Y: pt.Y})
	return Point3D{X: w.X, Y: w.Y, Z: pt.Z + f.ZMM}
}

// Location is one physical shared asset (rack slot, station, handover port, charger, elevator door).
// Its ID is a stable business identifier unique within the warehouse; operational state (occupied/lock) lives separately.
type Location struct {
	ID           string       `json:"id"`
	FloorID      string       `json:"floorId"`
	Kind         LocationKind `json:"kind"`
	XMM          float64      `json:"xMm"`
	YMM          float64      `json:"yMm"`
	ZMM          float64      `json:"zMm"`
	ApproachDegs []float64    `json:"approachDegs"`
	SizeMM       Dimensions3D `json:"sizeMm"`
	MaxPayloadKg float64      `json:"maxPayloadKg"`
	Enabled      bool         `json:"enabled"`
}

// DoorSide identifies which cabin opening of an elevator serves a floor.
type DoorSide string

const (
	DoorFront DoorSide = "FRONT"
	DoorBack  DoorSide = "BACK"
)

// ElevatorDoor binds one floor opening of an elevator to a Tier-2 ELEVATOR_DOOR location.
// Elevation equals floor.ZMM + ZOffsetMM (avoids duplicating floor Z).
type ElevatorDoor struct {
	FloorID    string   `json:"floorId"`
	LocationID string   `json:"locationId"`
	Side       DoorSide `json:"side"`
	ZOffsetMM  float64  `json:"zOffsetMm,omitempty"`
}

// Elevator connects two or more floors within a warehouse using a single elevatorId.
type Elevator struct {
	ID       string         `json:"id"`
	DeviceID string         `json:"deviceId,omitempty"`
	Doors    []ElevatorDoor `json:"doors"`
}

// WarehouseZone defines a polygonal region on one warehouse floor (Warehouse Frame).
type WarehouseZone struct {
	ID      string    `json:"id"`
	FloorID string    `json:"floorId"`
	Name    string    `json:"name"`
	Kind    ZoneKind  `json:"kind"`
	Polygon []Point2D `json:"polygon"`
}

// ---- TIER 3: Toggleable Device Layers (DIRECT vs VENDOR_MANAGED) ----

// ControlMode distinguishes self-dispatched fleets from vendor-managed subsystems.
type ControlMode string

const (
	ControlDirect        ControlMode = "DIRECT"
	ControlVendorManaged ControlMode = "VENDOR_MANAGED"
)

// PLCAddress holds the native rack/port address for PLC-controlled AS/RS cranes.
type PLCAddress struct {
	Row   int `json:"row,omitempty"`
	Rack  int `json:"rack,omitempty"`
	Level int `json:"level,omitempty"`
	Area  int `json:"area,omitempty"`
}

// LocationBinding maps a shared Tier-2 locationId to the layer's native target.
// DIRECT layers bind to NodeID; VENDOR_MANAGED layers bind to VendorStationID or PLCAddr.
type LocationBinding struct {
	LocationID      string      `json:"locationId"`
	NodeID          string      `json:"nodeId,omitempty"`
	VendorStationID string      `json:"vendorStationId,omitempty"`
	PLCAddr         *PLCAddress `json:"plcAddr,omitempty"`
}

// GraphNode is one navigation waypoint inside a DIRECT layer (Warehouse Frame).
type GraphNode struct {
	ID      string  `json:"id"`
	FloorID string  `json:"floorId"`
	XMM     float64 `json:"xMm"`
	YMM     float64 `json:"yMm"`
}

// GraphEdge connects two GraphNodes inside a DIRECT layer.
type GraphEdge struct {
	ID            string  `json:"id"`
	FloorID       string  `json:"floorId"`
	From          string  `json:"from"`
	To            string  `json:"to"`
	Shape         string  `json:"shape,omitempty"` // "LINE" | "BEZIER"
	Bidirectional bool    `json:"bidirectional"`
	LengthMM      float64 `json:"lengthMm,omitempty"`
	MaxSpeedMMPS  float64 `json:"maxSpeedMmps,omitempty"`
	MaxWeightKg   float64 `json:"maxWeightKg,omitempty"`
	MinWidthMM    float64 `json:"minWidthMm,omitempty"`
}

// LayerGraph stores the navigation graph owned by a DIRECT device layer.
type LayerGraph struct {
	Nodes []GraphNode `json:"nodes"`
	Edges []GraphEdge `json:"edges"`
}

// DeviceLayer is one toggleable Tier-3 vendor/device layer inside a warehouse.
type DeviceLayer struct {
	ID          string            `json:"id"`
	Name        string            `json:"name,omitempty"`
	DeviceClass string            `json:"deviceClass"`
	ControlMode ControlMode       `json:"controlMode"`
	Enabled     bool              `json:"enabled"`
	Frames      []LayerFrame      `json:"frames"`
	Bindings    []LocationBinding `json:"bindings"`
	Graph       *LayerGraph       `json:"graph,omitempty"`
}

// WarehouseMap is one versioned Tier-2 + Tier-3 map for a globally-unique warehouseId.
// NOTE: Only publish a new WarehouseMap version when the warehouse is stopped (no active jobs).
type WarehouseMap struct {
	ID          string          `json:"id"`
	WarehouseID string          `json:"warehouseId"`
	Name        string          `json:"name"`
	Version     int             `json:"version"`
	Status      MapStatus       `json:"status"`
	Floors      []Floor         `json:"floors"`
	Locations   []Location      `json:"locations"`
	Elevators   []Elevator      `json:"elevators"`
	Zones       []WarehouseZone `json:"zones"`
	Layers      []DeviceLayer   `json:"layers"`
	CreatedAt   time.Time       `json:"createdAt"`
	UpdatedAt   time.Time       `json:"updatedAt"`
	PublishedAt *time.Time      `json:"publishedAt,omitempty"`
}

// WarehouseMapSummary is the lightweight header for listing WarehouseMap versions.
type WarehouseMapSummary struct {
	ID            string     `json:"id"`
	WarehouseID   string     `json:"warehouseId"`
	Name          string     `json:"name"`
	Version       int        `json:"version"`
	Status        MapStatus  `json:"status"`
	LocationCount int        `json:"locationCount"`
	LayerCount    int        `json:"layerCount"`
	ZoneCount     int        `json:"zoneCount"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	PublishedAt   *time.Time `json:"publishedAt,omitempty"`
}

// Summary builds a lightweight header for w.
func (w WarehouseMap) Summary() WarehouseMapSummary {
	return WarehouseMapSummary{
		ID: w.ID, WarehouseID: w.WarehouseID, Name: w.Name, Version: w.Version, Status: w.Status,
		LocationCount: len(w.Locations), LayerCount: len(w.Layers), ZoneCount: len(w.Zones),
		UpdatedAt: w.UpdatedAt, PublishedAt: w.PublishedAt,
	}
}

// Validate verifies structural integrity across Tier 2 (floors, locations, elevators, zones)
// and Tier 3 (DIRECT vs VENDOR_MANAGED layers, bindings, and per-floor Affine frames).
func (w WarehouseMap) Validate() error {
	if w.WarehouseID == "" || w.Name == "" {
		return fmt.Errorf("%w: warehouseId and name are required", ErrInvalidMap)
	}
	if len(w.Floors) == 0 {
		return fmt.Errorf("%w: at least one floor is required", ErrInvalidMap)
	}

	floors := make(map[string]Floor, len(w.Floors))
	for _, fl := range w.Floors {
		if fl.ID == "" {
			return fmt.Errorf("%w: floor id is required", ErrInvalidMap)
		}
		if _, dup := floors[fl.ID]; dup {
			return fmt.Errorf("%w: duplicate floor id %q", ErrInvalidMap, fl.ID)
		}
		floors[fl.ID] = fl
	}

	locs := make(map[string]Location, len(w.Locations))
	for _, l := range w.Locations {
		if l.ID == "" {
			return fmt.Errorf("%w: location id is required", ErrInvalidMap)
		}
		if _, dup := locs[l.ID]; dup {
			return fmt.Errorf("%w: duplicate locationId %q", ErrInvalidMap, l.ID)
		}
		if _, ok := floors[l.FloorID]; !ok {
			return fmt.Errorf("%w: location %q references unknown floor %q", ErrInvalidMap, l.ID, l.FloorID)
		}
		if !validLocationKind(l.Kind) {
			return fmt.Errorf("%w: location %q has unknown kind %q", ErrInvalidMap, l.ID, l.Kind)
		}
		if len(l.ApproachDegs) == 0 {
			return fmt.Errorf("%w: location %q requires at least one approachDegs entry", ErrInvalidMap, l.ID)
		}
		if l.SizeMM.LengthMM < 0 || l.SizeMM.WidthMM < 0 || l.SizeMM.HeightMM < 0 || l.MaxPayloadKg < 0 {
			return fmt.Errorf("%w: location %q has negative dimensions or maxPayloadKg", ErrInvalidMap, l.ID)
		}
		locs[l.ID] = l
	}

	elevs := make(map[string]struct{}, len(w.Elevators))
	for _, el := range w.Elevators {
		if el.ID == "" {
			return fmt.Errorf("%w: elevator id is required", ErrInvalidMap)
		}
		if _, dup := elevs[el.ID]; dup {
			return fmt.Errorf("%w: duplicate elevator id %q", ErrInvalidMap, el.ID)
		}
		if len(el.Doors) < 2 {
			return fmt.Errorf("%w: elevator %q needs at least 2 doors", ErrInvalidMap, el.ID)
		}
		doorKeys := map[string]struct{}{}
		for _, d := range el.Doors {
			if _, ok := floors[d.FloorID]; !ok {
				return fmt.Errorf("%w: elevator %q door references unknown floor %q", ErrInvalidMap, el.ID, d.FloorID)
			}
			loc, ok := locs[d.LocationID]
			if !ok {
				return fmt.Errorf("%w: elevator %q door references unknown location %q", ErrInvalidMap, el.ID, d.LocationID)
			}
			if loc.Kind != LocElevatorDoor {
				return fmt.Errorf("%w: elevator %q door location %q must have kind ELEVATOR_DOOR", ErrInvalidMap, el.ID, d.LocationID)
			}
			if loc.FloorID != d.FloorID {
				return fmt.Errorf("%w: elevator %q door floor %q mismatches location floor %q", ErrInvalidMap, el.ID, d.FloorID, loc.FloorID)
			}
			if d.Side != "" && d.Side != DoorFront && d.Side != DoorBack {
				return fmt.Errorf("%w: elevator %q has invalid door side %q", ErrInvalidMap, el.ID, d.Side)
			}
			dk := d.FloorID + ":" + string(d.Side)
			if _, dup := doorKeys[dk]; dup {
				return fmt.Errorf("%w: elevator %q has duplicate door on %s", ErrInvalidMap, el.ID, dk)
			}
			doorKeys[dk] = struct{}{}
		}
		elevs[el.ID] = struct{}{}
	}

	zones := make(map[string]struct{}, len(w.Zones))
	for _, z := range w.Zones {
		if z.ID == "" {
			return fmt.Errorf("%w: zone id is required", ErrInvalidMap)
		}
		if _, dup := zones[z.ID]; dup {
			return fmt.Errorf("%w: duplicate zone id %q", ErrInvalidMap, z.ID)
		}
		if _, ok := floors[z.FloorID]; !ok {
			return fmt.Errorf("%w: zone %q references unknown floor %q", ErrInvalidMap, z.ID, z.FloorID)
		}
		if len(z.Polygon) < 3 {
			return fmt.Errorf("%w: zone %q polygon needs at least 3 points", ErrInvalidMap, z.ID)
		}
		zones[z.ID] = struct{}{}
	}

	layers := make(map[string]struct{}, len(w.Layers))
	for _, ly := range w.Layers {
		if ly.ID == "" || ly.DeviceClass == "" {
			return fmt.Errorf("%w: layer id and deviceClass are required", ErrInvalidMap)
		}
		if _, dup := layers[ly.ID]; dup {
			return fmt.Errorf("%w: duplicate layer id %q", ErrInvalidMap, ly.ID)
		}
		if ly.ControlMode != ControlDirect && ly.ControlMode != ControlVendorManaged {
			return fmt.Errorf("%w: layer %q has unknown controlMode %q", ErrInvalidMap, ly.ID, ly.ControlMode)
		}

		// Validate per-floor affine frames.
		frameKeys := map[string]struct{}{}
		for _, fr := range ly.Frames {
			if _, ok := floors[fr.FloorID]; !ok {
				return fmt.Errorf("%w: layer %q frame references unknown floor %q", ErrInvalidMap, ly.ID, fr.FloorID)
			}
			if err := fr.Validate(); err != nil {
				return fmt.Errorf("%w: layer %q: %v", ErrInvalidMap, ly.ID, err)
			}
			fk := fr.DeviceID + "@" + fr.FloorID
			if _, dup := frameKeys[fk]; dup {
				return fmt.Errorf("%w: layer %q has duplicate frame for %q", ErrInvalidMap, ly.ID, fk)
			}
			frameKeys[fk] = struct{}{}
		}

		// Validate graph and bindings according to ControlMode.
		var graphNodes map[string]GraphNode
		switch ly.ControlMode {
		case ControlDirect:
			if ly.Graph == nil || len(ly.Graph.Nodes) == 0 {
				return fmt.Errorf("%w: DIRECT layer %q requires graph nodes", ErrInvalidMap, ly.ID)
			}
			graphNodes = make(map[string]GraphNode, len(ly.Graph.Nodes))
			for _, n := range ly.Graph.Nodes {
				if n.ID == "" {
					return fmt.Errorf("%w: layer %q graph node id is required", ErrInvalidMap, ly.ID)
				}
				if _, dup := graphNodes[n.ID]; dup {
					return fmt.Errorf("%w: layer %q duplicate graph node %q", ErrInvalidMap, ly.ID, n.ID)
				}
				if _, ok := floors[n.FloorID]; !ok {
					return fmt.Errorf("%w: layer %q node %q references unknown floor %q", ErrInvalidMap, ly.ID, n.ID, n.FloorID)
				}
				graphNodes[n.ID] = n
			}
			edgeIDs := map[string]struct{}{}
			for _, e := range ly.Graph.Edges {
				if e.ID == "" {
					return fmt.Errorf("%w: layer %q edge id is required", ErrInvalidMap, ly.ID)
				}
				if _, dup := edgeIDs[e.ID]; dup {
					return fmt.Errorf("%w: layer %q duplicate edge %q", ErrInvalidMap, ly.ID, e.ID)
				}
				if _, ok := floors[e.FloorID]; !ok {
					return fmt.Errorf("%w: layer %q edge %q references unknown floor %q", ErrInvalidMap, ly.ID, e.ID, e.FloorID)
				}
				fn, okF := graphNodes[e.From]
				tn, okT := graphNodes[e.To]
				if !okF || !okT {
					return fmt.Errorf("%w: layer %q edge %q connects unknown node (%q -> %q)", ErrInvalidMap, ly.ID, e.ID, e.From, e.To)
				}
				if e.From == e.To {
					return fmt.Errorf("%w: layer %q edge %q is a self-loop", ErrInvalidMap, ly.ID, e.ID)
				}
				if fn.FloorID != e.FloorID || tn.FloorID != e.FloorID {
					return fmt.Errorf("%w: layer %q edge %q nodes must lie on floor %q", ErrInvalidMap, ly.ID, e.ID, e.FloorID)
				}
				edgeIDs[e.ID] = struct{}{}
			}

		case ControlVendorManaged:
			if ly.Graph != nil && (len(ly.Graph.Nodes) > 0 || len(ly.Graph.Edges) > 0) {
				return fmt.Errorf("%w: VENDOR_MANAGED layer %q must not embed vendor graph nodes/edges", ErrInvalidMap, ly.ID)
			}
		}

		boundLocs := map[string]struct{}{}
		for _, b := range ly.Bindings {
			loc, ok := locs[b.LocationID]
			if !ok {
				return fmt.Errorf("%w: layer %q binding references unknown locationId %q", ErrInvalidMap, ly.ID, b.LocationID)
			}
			if _, dup := boundLocs[b.LocationID]; dup {
				return fmt.Errorf("%w: layer %q duplicate binding for locationId %q", ErrInvalidMap, ly.ID, b.LocationID)
			}
			if ly.ControlMode == ControlDirect {
				gn, ok := graphNodes[b.NodeID]
				if !ok {
					return fmt.Errorf("%w: DIRECT layer %q binding for %q references unknown nodeId %q", ErrInvalidMap, ly.ID, b.LocationID, b.NodeID)
				}
				if gn.FloorID != loc.FloorID {
					return fmt.Errorf("%w: DIRECT layer %q binding for %q floor %q mismatches node floor %q", ErrInvalidMap, ly.ID, b.LocationID, loc.FloorID, gn.FloorID)
				}
			} else if b.VendorStationID == "" && b.PLCAddr == nil {
				return fmt.Errorf("%w: VENDOR_MANAGED layer %q binding for %q needs vendorStationId or plcAddr", ErrInvalidMap, ly.ID, b.LocationID)
			}
			boundLocs[b.LocationID] = struct{}{}
		}
		layers[ly.ID] = struct{}{}
	}
	return nil
}

// FloorByID returns the floor matching floorID.
func (w WarehouseMap) FloorByID(floorID string) (Floor, bool) {
	for _, fl := range w.Floors {
		if fl.ID == floorID {
			return fl, true
		}
	}
	return Floor{}, false
}

// LocationsFiltered returns locations optionally filtered by floorID and enabled status.
func (w WarehouseMap) LocationsFiltered(floorID string, onlyEnabled bool) []Location {
	out := make([]Location, 0, len(w.Locations))
	for _, l := range w.Locations {
		if floorID != "" && l.FloorID != floorID {
			continue
		}
		if onlyEnabled && !l.Enabled {
			continue
		}
		out = append(out, l)
	}
	return out
}

// ElevatorDoorZ returns the effective elevation (floor.ZMM + door.ZOffsetMM) of an elevator door.
func (w WarehouseMap) ElevatorDoorZ(elevatorID, floorID string) (float64, bool) {
	fl, ok := w.FloorByID(floorID)
	if !ok {
		return 0, false
	}
	for _, el := range w.Elevators {
		if el.ID != elevatorID {
			continue
		}
		for _, d := range el.Doors {
			if d.FloorID == floorID {
				return fl.ZMM + d.ZOffsetMM, true
			}
		}
	}
	return 0, false
}

// FrameFor finds the best matching per-floor LayerFrame across enabled layers (or the explicitly named layerID).
// Priority: (deviceId, floorId) -> (layerId, floorId) -> (deviceClass, floorId).
func (w WarehouseMap) FrameFor(layerID, deviceClass, deviceID, floorID string) (LayerFrame, string, bool) {
	matchesLayer := func(ly DeviceLayer) bool {
		if layerID != "" {
			return ly.ID == layerID
		}
		return ly.Enabled
	}
	// 1. Exact deviceId + floorId
	if deviceID != "" {
		for _, ly := range w.Layers {
			if !matchesLayer(ly) {
				continue
			}
			for _, fr := range ly.Frames {
				if fr.DeviceID == deviceID && fr.FloorID == floorID {
					return fr, ly.ID, true
				}
			}
		}
	}
	// 2. Explicit layerId + floorId (class-wide frame where DeviceID == "")
	if layerID != "" {
		for _, ly := range w.Layers {
			if ly.ID != layerID {
				continue
			}
			for _, fr := range ly.Frames {
				if fr.DeviceID == "" && fr.FloorID == floorID {
					return fr, ly.ID, true
				}
			}
		}
	}
	// 3. Enabled layer matching deviceClass + floorId
	if deviceClass != "" {
		for _, ly := range w.Layers {
			if !matchesLayer(ly) || ly.DeviceClass != deviceClass {
				continue
			}
			for _, fr := range ly.Frames {
				if fr.DeviceID == "" && fr.FloorID == floorID {
					return fr, ly.ID, true
				}
			}
		}
	}
	return LayerFrame{}, "", false
}

// LocalToWarehouse converts device-local 3D mm coordinates on floorID into Warehouse Frame (mm).
func (w WarehouseMap) LocalToWarehouse(layerID, deviceClass, deviceID, floorID string, local Point3D) (Point3D, error) {
	fl, ok := w.FloorByID(floorID)
	if !ok {
		return Point3D{}, fmt.Errorf("%w: unknown floor %q", ErrInvalidMap, floorID)
	}
	fr, _, ok := w.FrameFor(layerID, deviceClass, deviceID, floorID)
	if !ok {
		return Point3D{}, fmt.Errorf("%w: layer=%q class=%q device=%q floor=%q", ErrFrameNotFound, layerID, deviceClass, deviceID, floorID)
	}
	floorPt, err := fr.LocalToFloor(local)
	if err != nil {
		return Point3D{}, err
	}
	return fl.FloorToWarehouse(floorPt), nil
}

// LocalToSite converts device-local coordinates all the way into Site World Frame (mm).
func (w WarehouseMap) LocalToSite(site *SiteMap, layerID, deviceClass, deviceID, floorID string, local Point3D) (Point3D, error) {
	whPt, err := w.LocalToWarehouse(layerID, deviceClass, deviceID, floorID, local)
	if err != nil {
		return Point3D{}, err
	}
	if site == nil {
		return whPt, nil
	}
	pl, ok := site.PlacementFor(w.WarehouseID)
	if !ok {
		return whPt, nil
	}
	return pl.WarehouseToSite(whPt), nil
}

// ResolveBinding returns the native target for locationID inside layerID.
func (w WarehouseMap) ResolveBinding(layerID, locationID string) (LocationBinding, bool) {
	for _, ly := range w.Layers {
		if ly.ID != layerID {
			continue
		}
		for _, b := range ly.Bindings {
			if b.LocationID == locationID {
				return b, true
			}
		}
	}
	return LocationBinding{}, false
}

// ZonesAtFloor returns all zones on floorID whose polygon contains warehousePt.
func (w WarehouseMap) ZonesAtFloor(floorID string, warehousePt Point2D) []WarehouseZone {
	var out []WarehouseZone
	for _, z := range w.Zones {
		if z.FloorID == floorID && PointInPolygon(warehousePt, z.Polygon) {
			out = append(out, z)
		}
	}
	return out
}

func validLocationKind(k LocationKind) bool {
	switch k {
	case LocRackSlot, LocHandover, LocWorkstation, LocCharger, LocDoor, LocElevatorDoor, LocBuffer:
		return true
	default:
		return false
	}
}
