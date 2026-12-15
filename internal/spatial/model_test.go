package spatial

import (
	"errors"
	"testing"
)

func TestGenerateWarehouseMapValidAndQueries(t *testing.T) {
	m := GenerateWarehouseMap(GenerateRequest{Site: "SITE01", SafetyZoneName: "ZONE_A"})
	if err := m.Validate(); err != nil {
		t.Fatalf("generated map invalid: %v", err)
	}
	if len(m.SubMaps) != 2 || len(m.Frames) != 2 || len(m.Zones) != 1 {
		t.Fatalf("unexpected counts: subMaps=%d frames=%d zones=%d", len(m.SubMaps), len(m.Frames), len(m.Zones))
	}

	// AS/RS local (0, 1500, 800) maps to (-3000, 1500, 800) via "asrs" frame.
	world, err := m.ToWorld("asrs", "GANTRY_001", Point3D{X: 0, Y: 1500, Z: 800})
	if err != nil {
		t.Fatal(err)
	}
	if world.X != -3000 || world.Y != 1500 || world.Z != 800 {
		t.Fatalf("asrs world = %+v", world)
	}

	// Handover origin (0, 0) lies inside SAFE_HANDOVER_A.
	hits := m.ZonesAt("F1", Point2D{X: 0, Y: 0}, ZoneSafeArea)
	if len(hits) != 1 || hits[0].SafetyZone != "ZONE_A" {
		t.Fatalf("safe areas at (0,0) = %+v", hits)
	}
	if hits := m.ZonesAt("F1", Point2D{X: 5000, Y: 5000}, ZoneSafeArea); len(hits) != 0 {
		t.Fatalf("unexpected safe area hit at (5000,5000): %+v", hits)
	}

	// Nearest node to (-3010, 20) on F1 should be ASRS_RAIL_1.
	n, dist, ok := m.NearestNode("F1", Point2D{X: -3010, Y: 20}, 200)
	if !ok || n.ID != "ASRS_RAIL_1" || dist > 30 {
		t.Fatalf("nearest = %+v dist=%v ok=%v", n, dist, ok)
	}
}

func TestValidateRejectsBrokenMaps(t *testing.T) {
	base := func() FactoryMap {
		return FactoryMap{
			Site:    "S1",
			Name:    "M",
			SubMaps: []SubMap{{ID: "F1", Name: "Floor 1", Floor: 1}},
			Nodes: []Node{
				{ID: "N1", SubMapID: "F1", Kind: NodeTravel, XMM: 0, YMM: 0},
				{ID: "N2", SubMapID: "F1", Kind: NodeTravel, XMM: 1000, YMM: 0},
			},
		}
	}

	cases := []struct {
		name   string
		mutate func(*FactoryMap)
	}{
		{"no submaps", func(m *FactoryMap) { m.SubMaps = nil }},
		{"duplicate node", func(m *FactoryMap) { m.Nodes = append(m.Nodes, m.Nodes[0]) }},
		{"unknown submap", func(m *FactoryMap) { m.Nodes[0].SubMapID = "NOPE" }},
		{"bad kind", func(m *FactoryMap) { m.Nodes[0].Kind = "LASER" }},
		{"dangling edge", func(m *FactoryMap) { m.Edges = []Edge{{ID: "E1", SubMapID: "F1", From: "N1", To: "GHOST"}} }},
		{"self loop", func(m *FactoryMap) { m.Edges = []Edge{{ID: "E1", SubMapID: "F1", From: "N1", To: "N1"}} }},
		{"bad polygon", func(m *FactoryMap) { m.Zones = []Zone{{ID: "Z1", SubMapID: "F1", Kind: ZoneSafeArea, Polygon: []Point2D{{0, 0}, {1, 1}}}} }},
		{"duplicate frame", func(m *FactoryMap) { m.Frames = []Frame{{ID: "a"}, {ID: "a"}} }},
	}
	for _, tc := range cases {
		m := base()
		tc.mutate(&m)
		if err := m.Validate(); !errors.Is(err, ErrInvalidMap) {
			t.Errorf("%s: err = %v, want ErrInvalidMap", tc.name, err)
		}
	}
}

func TestImportMegviiStyleMapJSON(t *testing.T) {
	raw := `{
		"name": "Hetu Floor 1",
		"subMaps": [{
			"id": 11,
			"name": "PS Floor 1",
			"mapType": 11,
			"z": 1,
			"nodes": [
				{"id": "1001", "x": 0, "y": 0, "type": 1},
				{"id": "1002", "x": 1500, "y": 0, "type": 2}
			],
			"edges": [{"from": "1001", "to": "1002", "bidirectional": true}],
			"zones": [{"id": "Z102", "name": "Safe1", "type": 102, "polygon": [{"x":0,"y":0},{"x":1000,"y":0},{"x":1000,"y":1000}]}]
		}]
	}`
	m, err := ImportMapJSON("SITE01", []byte(raw))
	if err != nil {
		t.Fatalf("ImportMapJSON: %v", err)
	}
	if m.Site != "SITE01" || len(m.SubMaps) != 1 || len(m.Nodes) != 2 || len(m.Edges) != 1 || len(m.Zones) != 1 {
		t.Fatalf("imported = %+v", m)
	}
	if m.Nodes[1].Kind != NodeRackSlot {
		t.Fatalf("node 2 kind = %s, want RACK_SLOT", m.Nodes[1].Kind)
	}
}
