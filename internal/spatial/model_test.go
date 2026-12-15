package spatial

import (
	"errors"
	"testing"
)

func TestGenerateDemoValidAndTransforms(t *testing.T) {
	site, wh := GenerateDemo(DemoRequest{
		SiteID: "CHU_LAI_01", WarehouseID: "WH_MAIN_01",
	})
	if err := site.Validate(); err != nil {
		t.Fatalf("site invalid: %v", err)
	}
	if err := wh.Validate(); err != nil {
		t.Fatalf("warehouse invalid: %v", err)
	}

	// Shared Tier-2 location PORT-HANDOVER-01 binds cleanly to BOTH vendors differently.
	asrsBind, ok := wh.ResolveBinding("layer-asrs-s7", "PORT-HANDOVER-01")
	if !ok || asrsBind.PLCAddr == nil || asrsBind.PLCAddr.Area != 0 {
		t.Fatalf("asrs binding = %+v ok=%v", asrsBind, ok)
	}
	shBind, ok := wh.ResolveBinding("layer-shuttle-4w", "PORT-HANDOVER-01")
	if !ok || shBind.NodeID != "F1_N_0_0" {
		t.Fatalf("shuttle binding = %+v ok=%v", shBind, ok)
	}

	// Elevator elevation equals floor.ZMM + door.ZOffsetMM.
	z1, ok1 := wh.ElevatorDoorZ("ELEV_01", "F1")
	z2, ok2 := wh.ElevatorDoorZ("ELEV_01", "F2")
	if !ok1 || !ok2 || z1 != 0 || z2 != 2000 {
		t.Fatalf("elevator door Z = (%v,%v) ok=(%v,%v)", z1, z2, ok1, ok2)
	}

	// Full coordinate chain: Device Local -> Floor -> Warehouse -> Site (with warehouse rotated 90 deg at (5000, 1000)).
	site.Warehouses[0].OriginWorld = Point3D{X: 5000, Y: 1000, Z: 0}
	site.Warehouses[0].RotDeg = 90
	// AS/RS local (0, 2000, 500) -> Warehouse (1500, 2000, 500) -> Site rotated 90 deg CCW = (5000 - 2000, 1000 + 1500, 500) = (3000, 2500, 500).
	whPt, err := wh.LocalToWarehouse("", "asrs", "GANTRY_001", "F1", Point3D{X: 0, Y: 2000, Z: 500})
	if err != nil || !almostEq(whPt.X, 1500) || !almostEq(whPt.Y, 2000) || !almostEq(whPt.Z, 500) {
		t.Fatalf("LocalToWarehouse = %+v err=%v", whPt, err)
	}
	sitePt, err := wh.LocalToSite(&site, "", "asrs", "GANTRY_001", "F1", Point3D{X: 0, Y: 2000, Z: 500})
	if err != nil || !almostEq(sitePt.X, 3000) || !almostEq(sitePt.Y, 2500) || !almostEq(sitePt.Z, 500) {
		t.Fatalf("LocalToSite = %+v err=%v", sitePt, err)
	}
	backWH := site.Warehouses[0].SiteToWarehouse(sitePt)
	if !almostEq(backWH.X, whPt.X) || !almostEq(backWH.Y, whPt.Y) || !almostEq(backWH.Z, whPt.Z) {
		t.Fatalf("SiteToWarehouse round-trip = %+v want %+v", backWH, whPt)
	}

	// ZonesAtFloor containment: inside SAFE_HANDOVER_01 on F1, outside on F1, and wrong floor F2.
	if hits := wh.ZonesAtFloor("F1", Point2D{X: 1500, Y: 0}); len(hits) != 1 || hits[0].ID != "SAFE_HANDOVER_01" || hits[0].Kind != ZoneSafeArea {
		t.Fatalf("ZonesAtFloor inside = %+v", hits)
	}
	if hits := wh.ZonesAtFloor("F1", Point2D{X: 1500, Y: 5000}); len(hits) != 0 {
		t.Fatalf("ZonesAtFloor outside = %+v, want empty", hits)
	}
	if hits := wh.ZonesAtFloor("F2", Point2D{X: 1500, Y: 0}); len(hits) != 0 {
		t.Fatalf("ZonesAtFloor wrong floor = %+v, want empty", hits)
	}

	// Toggling a layer off excludes it from class-level FrameFor lookup.
	wh.Layers[0].Enabled = false
	if _, _, ok := wh.FrameFor("", "asrs", "GANTRY_001", "F1"); ok {
		t.Fatal("disabled layer should not match default FrameFor")
	}
	if _, _, ok := wh.FrameFor("layer-asrs-s7", "asrs", "GANTRY_001", "F1"); !ok {
		t.Fatal("explicit layerID lookup should still resolve disabled layer")
	}
}

func TestWarehouseMapValidateRules(t *testing.T) {
	_, base := GenerateDemo(DemoRequest{})
	clone := func() WarehouseMap {
		_, w := GenerateDemo(DemoRequest{})
		return w
	}

	cases := []struct {
		name   string
		mutate func(*WarehouseMap)
	}{
		{"vendor managed cannot embed graph", func(w *WarehouseMap) {
			w.Layers[0].Graph = &LayerGraph{Nodes: []GraphNode{{ID: "X", FloorID: "F1"}}}
		}},
		{"direct requires graph", func(w *WarehouseMap) {
			w.Layers[1].Graph = nil
		}},
		{"direct binding wrong floor", func(w *WarehouseMap) {
			w.Layers[1].Bindings[0].NodeID = "F2_N_0_0" // PORT-HANDOVER-01 is on F1
		}},
		{"vendor binding missing target", func(w *WarehouseMap) {
			w.Layers[0].Bindings[0].PLCAddr = nil
			w.Layers[0].Bindings[0].VendorStationID = ""
		}},
		{"duplicate locationId", func(w *WarehouseMap) {
			w.Locations = append(w.Locations, w.Locations[0])
		}},
		{"elevator needs >=2 doors", func(w *WarehouseMap) {
			w.Elevators[0].Doors = w.Elevators[0].Doors[:1]
		}},
		{"elevator door must point to ELEVATOR_DOOR", func(w *WarehouseMap) {
			w.Elevators[0].Doors[0].LocationID = "PORT-HANDOVER-01"
		}},
		{"calibrated frame needs >=4 points", func(w *WarehouseMap) {
			w.Layers[0].Frames[0].ControlPoints = w.Layers[0].Frames[0].ControlPoints[:3]
		}},
		{"location requires approachDegs", func(w *WarehouseMap) {
			w.Locations[0].ApproachDegs = nil
		}},
		{"no floors", func(w *WarehouseMap) {
			w.Floors = nil
		}},
		{"unknown location kind", func(w *WarehouseMap) {
			w.Locations[0].Kind = "LASER"
		}},
		{"duplicate direct graph node", func(w *WarehouseMap) {
			w.Layers[1].Graph.Nodes = append(w.Layers[1].Graph.Nodes, w.Layers[1].Graph.Nodes[0])
		}},
		{"graph node unknown floor", func(w *WarehouseMap) {
			w.Layers[1].Graph.Nodes[0].FloorID = "NOPE"
		}},
		{"dangling direct edge", func(w *WarehouseMap) {
			w.Layers[1].Graph.Edges = append(w.Layers[1].Graph.Edges, GraphEdge{
				ID: "E_GHOST", FloorID: "F1", From: "F1_N_0_0", To: "GHOST",
			})
		}},
		{"self-loop direct edge", func(w *WarehouseMap) {
			w.Layers[1].Graph.Edges = append(w.Layers[1].Graph.Edges, GraphEdge{
				ID: "E_SELF", FloorID: "F1", From: "F1_N_0_0", To: "F1_N_0_0",
			})
		}},
		{"direct edge crossing floors", func(w *WarehouseMap) {
			w.Layers[1].Graph.Edges = append(w.Layers[1].Graph.Edges, GraphEdge{
				ID: "E_CROSS", FloorID: "F1", From: "F1_N_0_0", To: "F2_N_0_0",
			})
		}},
		{"zone polygon fewer than 3 points", func(w *WarehouseMap) {
			w.Zones[0].Polygon = []Point2D{{0, 0}, {100, 100}}
		}},
		{"duplicate layer frame for device and floor", func(w *WarehouseMap) {
			w.Layers[0].Frames = append(w.Layers[0].Frames, w.Layers[0].Frames[0])
		}},
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("base invalid: %v", err)
	}
	for _, tc := range cases {
		w := clone()
		tc.mutate(&w)
		if err := w.Validate(); !errors.Is(err, ErrInvalidMap) {
			t.Errorf("%s: err = %v, want ErrInvalidMap", tc.name, err)
		}
	}
}

func TestSiteMapValidateRejectsDuplicateWarehouse(t *testing.T) {
	s := SiteMap{
		SiteID: "S1", Name: "Site",
		Warehouses: []WarehousePlacement{{WarehouseID: "WH1"}, {WarehouseID: "WH1"}},
	}
	if err := s.Validate(); !errors.Is(err, ErrInvalidMap) {
		t.Fatalf("duplicate warehouse err = %v, want ErrInvalidMap", err)
	}
}
