package spatial

import (
	"fmt"
	"math"
)

// ThreeTierDemoRequest parameterizes the demo SiteMap + WarehouseMap generator.
type ThreeTierDemoRequest struct {
	SiteID      string  `json:"siteId"`
	WarehouseID string  `json:"warehouseId"`
	Name        string  `json:"name"`
	ASRSBays    int     `json:"asrsBays"`
	ASRSLevels  int     `json:"asrsLevels"`
	ShuttleCols int     `json:"shuttleCols"`
	ShuttleRows int     `json:"shuttleRows"`
	Floors      int     `json:"floors"`
	PitchMM     float64 `json:"pitchMm"`
}

// GenerateThreeTierDemo builds a valid Tier-1 SiteMap and Tier-2/3 WarehouseMap
// combining a VENDOR_MANAGED AS/RS layer (no graph, PLC bindings) and a DIRECT
// 4-Way Shuttle layer (graph + node bindings) sharing common Tier-2 locations and an elevator.
func GenerateThreeTierDemo(req ThreeTierDemoRequest) (SiteMap, WarehouseMap) {
	if req.SiteID == "" {
		req.SiteID = "SITE01"
	}
	if req.WarehouseID == "" {
		req.WarehouseID = "WH_MAIN_01"
	}
	if req.Name == "" {
		req.Name = "Kho Da Hang AS/RS & Shuttle"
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
	if req.Floors <= 0 {
		req.Floors = 2
	}
	if req.PitchMM <= 0 {
		req.PitchMM = 1500
	}

	const asrsX = 1500.0
	const shuttleOffsetX = 4500.0
	stdPallet := Dimensions3D{LengthMM: 1200, WidthMM: 1000, HeightMM: 1400}

	site := SiteMap{
		SiteID: req.SiteID,
		Name:   "Nha May " + req.SiteID,
		Status: StatusDraft,
		Warehouses: []WarehousePlacement{
			{
				WarehouseID: req.WarehouseID,
				Name:        req.Name,
				OriginWorld: Point3D{X: 0, Y: 0, Z: 0},
				RotDeg:      0,
			},
		},
	}

	width := shuttleOffsetX + float64(req.ShuttleCols)*req.PitchMM + 2000
	height := math.Max(float64(req.ASRSBays), float64(req.ShuttleRows))*req.PitchMM + 2000

	wh := WarehouseMap{
		WarehouseID: req.WarehouseID,
		Name:        req.Name,
		Status:      StatusDraft,
	}

	asrsLayer := DeviceLayer{
		ID:          "layer-asrs-s7",
		Name:        "AS/RS Crane Siemens S7 (DB999)",
		DeviceClass: "asrs",
		ControlMode: ControlVendorManaged,
		Enabled:     true,
		Frames: []LayerFrame{
			{
				DeviceID:        "GANTRY_001",
				FloorID:         "F1",
				CalibrationMode: CalibrationCalibrated,
				Matrix:          RigidMatrix(asrsX, 0, 0),
				ControlPoints: []ControlPoint{
					{Local: Point2D{0, 0}, World: Point2D{asrsX, 0}},
					{Local: Point2D{0, 3000}, World: Point2D{asrsX, 3000}},
					{Local: Point2D{1000, 0}, World: Point2D{asrsX + 1000, 0}},
					{Local: Point2D{1000, 3000}, World: Point2D{asrsX + 1000, 3000}},
				},
				MaxAllowedErrorMM: DefaultMaxAffineErrorMM,
			},
			{
				FloorID:           "F1",
				CalibrationMode:   CalibrationManualRigid,
				Matrix:            RigidMatrix(asrsX, 0, 0),
				MaxAllowedErrorMM: DefaultMaxAffineErrorMM,
			},
		},
	}

	shuttleLayer := DeviceLayer{
		ID:          "layer-shuttle-4w",
		Name:        "4-Way Pallet Shuttle (Direct)",
		DeviceClass: "shuttle",
		ControlMode: ControlDirect,
		Enabled:     true,
		Graph:       &LayerGraph{},
	}

	var elevDoors []ElevatorDoor

	// Shared handover port between AS/RS and Shuttle on Floor 1.
	wh.Locations = append(wh.Locations, Location{
		ID: "PORT-HANDOVER-01", FloorID: "F1", Kind: LocHandover,
		XMM: shuttleOffsetX, YMM: 0, ZMM: 0,
		ApproachDegs: []float64{0, 180}, SizeMM: stdPallet, MaxPayloadKg: 1500, Enabled: true,
	})
	asrsLayer.Bindings = append(asrsLayer.Bindings, LocationBinding{
		LocationID: "PORT-HANDOVER-01",
		PLCAddr:    &PLCAddress{Area: 0},
	})

	// Tier-2 AS/RS rack slots + Tier-3 PLC DB999 bindings (no graph!).
	for b := 1; b <= req.ASRSBays; b++ {
		y := float64(b) * req.PitchMM
		for _, side := range []struct {
			rack int
			dx   float64
			deg  float64
		}{{1, -900, 0}, {2, 900, 180}} {
			locID := fmt.Sprintf("ASRS-R%02d-K%d-L01", b, side.rack)
			wh.Locations = append(wh.Locations, Location{
				ID: locID, FloorID: "F1", Kind: LocRackSlot,
				XMM: asrsX + side.dx, YMM: y, ZMM: 0,
				ApproachDegs: []float64{side.deg}, SizeMM: stdPallet, MaxPayloadKg: 1500, Enabled: true,
			})
			asrsLayer.Bindings = append(asrsLayer.Bindings, LocationBinding{
				LocationID: locID,
				PLCAddr:    &PLCAddress{Row: b, Rack: side.rack, Level: 1},
			})
		}
	}

	// Floors + Shuttle DIRECT graph + shared Tier-2 locations + Elevator doors.
	for f := 1; f <= req.Floors; f++ {
		flID := fmt.Sprintf("F%d", f)
		zMM := float64(f-1) * 2000
		wh.Floors = append(wh.Floors, Floor{
			ID: flID, Name: fmt.Sprintf("Tầng %d", f), Floor: f,
			ZMM: zMM, WidthMM: width, HeightMM: height,
		})
		shuttleLayer.Frames = append(shuttleLayer.Frames, LayerFrame{
			FloorID:           flID,
			CalibrationMode:   CalibrationManualRigid,
			Matrix:            RigidMatrix(shuttleOffsetX, 0, 0),
			MaxAllowedErrorMM: DefaultMaxAffineErrorMM,
		})

		for r := 0; r < req.ShuttleRows; r++ {
			for c := 0; c < req.ShuttleCols; c++ {
				nodeID := fmt.Sprintf("%s_N_%d_%d", flID, c, r)
				x := shuttleOffsetX + float64(c)*req.PitchMM
				y := float64(r) * req.PitchMM
				shuttleLayer.Graph.Nodes = append(shuttleLayer.Graph.Nodes, GraphNode{
					ID: nodeID, FloorID: flID, XMM: x, YMM: y,
				})
				if c > 0 {
					prev := fmt.Sprintf("%s_N_%d_%d", flID, c-1, r)
					shuttleLayer.Graph.Edges = append(shuttleLayer.Graph.Edges, GraphEdge{
						ID: fmt.Sprintf("E_%s_%s", prev, nodeID), FloorID: flID,
						From: prev, To: nodeID, Shape: "LINE", Bidirectional: true,
						LengthMM: req.PitchMM, MaxSpeedMMPS: 1500, MaxWeightKg: 1500, MinWidthMM: 1200,
					})
				}
				if r > 0 {
					prev := fmt.Sprintf("%s_N_%d_%d", flID, c, r-1)
					shuttleLayer.Graph.Edges = append(shuttleLayer.Graph.Edges, GraphEdge{
						ID: fmt.Sprintf("E_%s_%s", prev, nodeID), FloorID: flID,
						From: prev, To: nodeID, Shape: "LINE", Bidirectional: true,
						LengthMM: req.PitchMM, MaxSpeedMMPS: 1200, MaxWeightKg: 1500, MinWidthMM: 1200,
					})
				}

				switch {
				case f == 1 && c == 0 && r == 0:
					shuttleLayer.Bindings = append(shuttleLayer.Bindings, LocationBinding{
						LocationID: "PORT-HANDOVER-01", NodeID: nodeID,
					})
				case c == req.ShuttleCols-1 && r == 0:
					locID := fmt.Sprintf("CHG-%s-01", flID)
					wh.Locations = append(wh.Locations, Location{
						ID: locID, FloorID: flID, Kind: LocCharger,
						XMM: x, YMM: y, ZMM: zMM,
						ApproachDegs: []float64{180}, SizeMM: stdPallet, MaxPayloadKg: 1500, Enabled: true,
					})
					shuttleLayer.Bindings = append(shuttleLayer.Bindings, LocationBinding{
						LocationID: locID, NodeID: nodeID,
					})
				case req.Floors >= 2 && c == req.ShuttleCols-1 && r == req.ShuttleRows-1:
					locID := fmt.Sprintf("LOC-ELEV01-%s", flID)
					wh.Locations = append(wh.Locations, Location{
						ID: locID, FloorID: flID, Kind: LocElevatorDoor,
						XMM: x, YMM: y, ZMM: zMM,
						ApproachDegs: []float64{180}, SizeMM: stdPallet, MaxPayloadKg: 1500, Enabled: true,
					})
					shuttleLayer.Bindings = append(shuttleLayer.Bindings, LocationBinding{
						LocationID: locID, NodeID: nodeID,
					})
					elevDoors = append(elevDoors, ElevatorDoor{
						FloorID: flID, LocationID: locID, Side: DoorFront,
					})
				case c >= 1 && c <= req.ShuttleCols-2 && r >= 1:
					locID := fmt.Sprintf("SH-%s-C%02d-R%02d", flID, c, r)
					wh.Locations = append(wh.Locations, Location{
						ID: locID, FloorID: flID, Kind: LocRackSlot,
						XMM: x, YMM: y, ZMM: zMM,
						ApproachDegs: []float64{0, 180}, SizeMM: stdPallet, MaxPayloadKg: 1500, Enabled: true,
					})
					shuttleLayer.Bindings = append(shuttleLayer.Bindings, LocationBinding{
						LocationID: locID, NodeID: nodeID,
					})
				}
			}
		}
	}

	if len(elevDoors) >= 2 {
		wh.Elevators = append(wh.Elevators, Elevator{
			ID: "ELEV_01", DeviceID: "PLC_ELEV_01", Doors: elevDoors,
		})
	}

	wh.Zones = append(wh.Zones, WarehouseZone{
		ID: "SAFE_HANDOVER_01", FloorID: "F1", Name: "Vung giao nhan AS/RS - Shuttle", Kind: ZoneSafeArea,
		Polygon: []Point2D{
			{X: asrsX - 500, Y: -600},
			{X: shuttleOffsetX + 700, Y: -600},
			{X: shuttleOffsetX + 700, Y: 700},
			{X: asrsX - 500, Y: 700},
		},
	})

	wh.Layers = []DeviceLayer{asrsLayer, shuttleLayer}
	return site, wh
}
