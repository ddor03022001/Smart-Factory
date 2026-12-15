package spatial

import (
	"encoding/json"
	"fmt"
	"math"
)

// GenerateRequest parameterizes a multi-vendor warehouse map (AS/RS aisle +
// 4-Way Shuttle grid + Handover corridor + Affine frames + SafeArea).
type GenerateRequest struct {
	Site           string  `json:"site"`
	Name           string  `json:"name"`
	ASRSBays       int     `json:"asrsBays"`       // default 6
	ASRSLevels     int     `json:"asrsLevels"`     // default 4
	ShuttleCols    int     `json:"shuttleCols"`    // default 6
	ShuttleRows    int     `json:"shuttleRows"`    // default 5
	ShuttleFloors  int     `json:"shuttleFloors"`  // default 2
	PitchMM        float64 `json:"pitchMm"`        // grid spacing, default 1500
	ASRSOffsetXMM  float64 `json:"asrsOffsetXMm"`  // aisle center X in world frame, default -3000
	SafetyZoneName string  `json:"safetyZoneName"` // default "ZONE_A"
}

// GenerateWarehouseMap creates a valid multi-vendor FactoryMap ready for Draft/Publish.
func GenerateWarehouseMap(req GenerateRequest) FactoryMap {
	if req.Site == "" {
		req.Site = "SITE01"
	}
	if req.Name == "" {
		req.Name = "Smart Factory Multi-Vendor Layout"
	}
	if req.ASRSBays <= 0 {
		req.ASRSBays = 6
	}
	if req.ASRSLevels <= 0 {
		req.ASRSLevels = 4
	}
	if req.ShuttleCols <= 0 {
		req.ShuttleCols = 6
	}
	if req.ShuttleRows <= 0 {
		req.ShuttleRows = 5
	}
	if req.ShuttleFloors <= 0 {
		req.ShuttleFloors = 2
	}
	if req.PitchMM <= 0 {
		req.PitchMM = 1500
	}
	if req.ASRSOffsetXMM == 0 {
		req.ASRSOffsetXMM = -3000
	}
	if req.SafetyZoneName == "" {
		req.SafetyZoneName = "ZONE_A"
	}

	m := FactoryMap{
		Site:   req.Site,
		Name:   req.Name,
		Status: StatusDraft,
		Frames: []Frame{
			{ID: "asrs", DeviceClass: "asrs", TXMM: req.ASRSOffsetXMM, TYMM: 0, TZMM: 0, RotDeg: 0, ScaleX: 1, ScaleY: 1},
			{ID: "shuttle", DeviceClass: "shuttle", TXMM: 0, TYMM: 0, TZMM: 0, RotDeg: 0, ScaleX: 1, ScaleY: 1},
		},
	}

	width := float64(req.ShuttleCols)*req.PitchMM + math.Abs(req.ASRSOffsetXMM) + 3000
	height := math.Max(float64(req.ASRSBays), float64(req.ShuttleRows))*req.PitchMM + 3000

	for f := 1; f <= req.ShuttleFloors; f++ {
		smID := fmt.Sprintf("F%d", f)
		m.SubMaps = append(m.SubMaps, SubMap{
			ID: smID, Name: fmt.Sprintf("Tầng %d", f), Floor: f,
			WidthMM: width, HeightMM: height, MapType: "FLOOR",
		})
		zMM := float64(f-1) * 2000

		// 1. Shuttle 2D grid (cols x rows) on X >= 0.
		for r := 0; r < req.ShuttleRows; r++ {
			for c := 0; c < req.ShuttleCols; c++ {
				id := fmt.Sprintf("%s_N_%d_%d", smID, c, r)
				kind := NodeTravel
				pair := ""
				switch {
				case f == 1 && c == 0 && r == 0:
					kind = NodeHandover
					pair = "ASRS_SHUTTLE_PORT"
				case c == req.ShuttleCols-1 && r == 0:
					kind = NodeCharger
				case req.ShuttleFloors > 1 && c == req.ShuttleCols-1 && r == req.ShuttleRows-1:
					kind = NodeElevator
					pair = "ELEV_01"
				case c >= 1 && c <= req.ShuttleCols-2 && r >= 1:
					kind = NodeRackSlot
				}
				m.Nodes = append(m.Nodes, Node{
					ID: id, SubMapID: smID, Kind: kind,
					XMM: float64(c) * req.PitchMM, YMM: float64(r) * req.PitchMM, ZMM: zMM,
					Row: r + 1, Rack: c + 1, Level: f, PairCode: pair,
				})
				if c > 0 {
					prev := fmt.Sprintf("%s_N_%d_%d", smID, c-1, r)
					m.Edges = append(m.Edges, Edge{
						ID: fmt.Sprintf("E_%s_%s", prev, id), SubMapID: smID,
						From: prev, To: id, Bidirectional: true, LengthMM: req.PitchMM, MaxSpeedMMPS: 1500,
					})
				}
				if r > 0 {
					prev := fmt.Sprintf("%s_N_%d_%d", smID, c, r-1)
					m.Edges = append(m.Edges, Edge{
						ID: fmt.Sprintf("E_%s_%s", prev, id), SubMapID: smID,
						From: prev, To: id, Bidirectional: true, LengthMM: req.PitchMM, MaxSpeedMMPS: 1200,
					})
				}
			}
		}

		// 2. Floor 1 includes the AS/RS Crane aisle (left of X=0) and Handover link to Shuttle floor.
		if f == 1 {
			var prevRail string
			for b := 0; b < req.ASRSBays; b++ {
				y := float64(b) * req.PitchMM
				railID := fmt.Sprintf("ASRS_RAIL_%d", b+1)
				kind := NodeTravel
				pair := ""
				if b == 0 {
					kind = NodeHandover
					pair = "ASRS_SHUTTLE_PORT"
				}
				m.Nodes = append(m.Nodes, Node{
					ID: railID, SubMapID: smID, Kind: kind,
					XMM: req.ASRSOffsetXMM, YMM: y, ZMM: 0, Row: b + 1, PairCode: pair,
				})
				if prevRail != "" {
					m.Edges = append(m.Edges, Edge{
						ID: fmt.Sprintf("E_%s_%s", prevRail, railID), SubMapID: smID,
						From: prevRail, To: railID, Bidirectional: true, LengthMM: req.PitchMM, MaxSpeedMMPS: 500,
					})
				}
				prevRail = railID

				// Left & right rack slots flanking the crane rail (bays 2..N).
				if b > 0 {
					for _, side := range []struct {
						rack int
						dx   float64
					}{{1, -900}, {2, 900}} {
						slotID := fmt.Sprintf("ASRS_R%d_K%d", b+1, side.rack)
						m.Nodes = append(m.Nodes, Node{
							ID: slotID, SubMapID: smID, Kind: NodeRackSlot,
							XMM: req.ASRSOffsetXMM + side.dx, YMM: y, ZMM: 0,
							Row: b + 1, Rack: side.rack, Level: req.ASRSLevels,
						})
					}
				}
			}

			// Handover transfer edge connecting AS/RS Outfeed (ASRS_RAIL_1) to Shuttle Port (F1_N_0_0).
			m.Edges = append(m.Edges, Edge{
				ID: "E_ASRS_TO_SHUTTLE_PORT", SubMapID: smID,
				From: "ASRS_RAIL_1", To: "F1_N_0_0", Bidirectional: true,
				LengthMM: math.Abs(req.ASRSOffsetXMM), MaxSpeedMMPS: 800,
			})

			// Shared SafeArea covering the AS/RS <-> Shuttle handover corridor.
			m.Zones = append(m.Zones, Zone{
				ID: "SAFE_HANDOVER_A", SubMapID: smID,
				Name: "Vùng An Toàn Trung Chuyển AS/RS - Shuttle", Kind: ZoneSafeArea,
				SafetyZone: req.SafetyZoneName,
				Polygon: []Point2D{
					{X: req.ASRSOffsetXMM - 600, Y: -600},
					{X: 800, Y: -600},
					{X: 800, Y: 800},
					{X: req.ASRSOffsetXMM - 600, Y: 800},
				},
			})
		}
	}

	// Vertical elevator links between consecutive floors.
	for f := 1; f < req.ShuttleFloors; f++ {
		from := fmt.Sprintf("F%d_N_%d_%d", f, req.ShuttleCols-1, req.ShuttleRows-1)
		to := fmt.Sprintf("F%d_N_%d_%d", f+1, req.ShuttleCols-1, req.ShuttleRows-1)
		m.Edges = append(m.Edges, Edge{
			ID: fmt.Sprintf("E_ELEV_F%d_F%d", f, f+1), SubMapID: fmt.Sprintf("F%d", f),
			From: from, To: to, Bidirectional: true, LengthMM: 2000, MaxSpeedMMPS: 400,
		})
	}
	return m
}

// megviiMapDoc models the plain JSON .map structure observed on Megvii Hetu.
type megviiMapDoc struct {
	Name    string `json:"name"`
	SubMaps []struct {
		ID      int    `json:"id"`
		Name    string `json:"name"`
		MapType int    `json:"mapType"`
		Z       int    `json:"z"`
		Nodes   []struct {
			ID   string  `json:"id"`
			X    float64 `json:"x"`
			Y    float64 `json:"y"`
			Type int     `json:"type"`
		} `json:"nodes"`
		Edges []struct {
			From string `json:"from"`
			To   string `json:"to"`
			Bi   bool   `json:"bidirectional"`
		} `json:"edges"`
		Zones []struct {
			ID      string    `json:"id"`
			Name    string    `json:"name"`
			Type    int       `json:"type"`
			Polygon []Point2D `json:"polygon"`
		} `json:"zones"`
	} `json:"subMaps"`
}

// ImportMapJSON accepts either a canonical FactoryMap JSON or a Megvii-style .map JSON document.
func ImportMapJSON(site string, raw []byte) (FactoryMap, error) {
	var canonicalMap FactoryMap
	if err := json.Unmarshal(raw, &canonicalMap); err == nil && len(canonicalMap.SubMaps) > 0 && canonicalMap.SubMaps[0].ID != "" {
		if canonicalMap.Site == "" {
			canonicalMap.Site = site
		}
		if canonicalMap.Name == "" {
			canonicalMap.Name = "Imported Map"
		}
		canonicalMap.Status = StatusDraft
		if err := canonicalMap.Validate(); err != nil {
			return FactoryMap{}, err
		}
		return canonicalMap, nil
	}

	var doc megviiMapDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return FactoryMap{}, fmt.Errorf("%w: decode json: %v", ErrInvalidMap, err)
	}
	if len(doc.SubMaps) == 0 {
		return FactoryMap{}, fmt.Errorf("%w: no subMaps found in import file", ErrInvalidMap)
	}
	name := doc.Name
	if name == "" {
		name = "Imported Megvii Map"
	}
	out := FactoryMap{
		Site:   site,
		Name:   name,
		Status: StatusDraft,
		Frames: []Frame{{ID: "shuttle", DeviceClass: "shuttle", ScaleX: 1, ScaleY: 1}},
	}
	for i, sm := range doc.SubMaps {
		smID := fmt.Sprintf("SM_%d", sm.ID)
		if sm.ID == 0 {
			smID = fmt.Sprintf("SM_%d", i+1)
		}
		mapType := "FLOOR"
		if sm.MapType == 26 {
			mapType = "ELEVATOR"
		}
		smName := sm.Name
		if smName == "" {
			smName = smID
		}
		out.SubMaps = append(out.SubMaps, SubMap{ID: smID, Name: smName, Floor: sm.Z, MapType: mapType})
		for _, n := range sm.Nodes {
			kind := NodeTravel
			switch n.Type {
			case 2:
				kind = NodeRackSlot
			case 3:
				kind = NodeCharger
			case 4:
				kind = NodeHandover
			case 26:
				kind = NodeElevator
			}
			out.Nodes = append(out.Nodes, Node{
				ID: n.ID, SubMapID: smID, Kind: kind, XMM: n.X, YMM: n.Y, ZMM: float64(sm.Z) * 2000,
			})
		}
		for ei, e := range sm.Edges {
			out.Edges = append(out.Edges, Edge{
				ID: fmt.Sprintf("%s_E%d", smID, ei+1), SubMapID: smID,
				From: e.From, To: e.To, Bidirectional: e.Bi,
			})
		}
		for zi, z := range sm.Zones {
			zid := z.ID
			if zid == "" {
				zid = fmt.Sprintf("%s_Z%d", smID, zi+1)
			}
			out.Zones = append(out.Zones, Zone{
				ID: zid, SubMapID: smID, Name: z.Name, Kind: ZoneSafeArea, Polygon: z.Polygon,
			})
		}
	}
	if err := out.Validate(); err != nil {
		return FactoryMap{}, err
	}
	return out, nil
}
