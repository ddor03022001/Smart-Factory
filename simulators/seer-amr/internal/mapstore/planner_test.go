package mapstore

import (
	"math"
	"path/filepath"
	"testing"
)

func TestLoadRealMapsAndPlanRoute(t *testing.T) {
	mapsDir := filepath.Join("..", "..", "maps")
	store := NewStore(mapsDir)

	md, err := store.LoadOrSwitch("rd0202")
	if err != nil {
		t.Fatalf("LoadOrSwitch rd0202 failed: %v", err)
	}
	if len(md.Stations) != 24 {
		t.Fatalf("expected 24 stations in rd0202, got %d", len(md.Stations))
	}
	if len(md.Curves) != 60 {
		t.Fatalf("expected 60 curves in rd0202, got %d", len(md.Curves))
	}
	if len(md.NormalPos) < 30000 {
		t.Fatalf("expected >30000 wall points in rd0202, got %d", len(md.NormalPos))
	}
	if md.MD5 == "" {
		t.Fatalf("expected non-empty MD5")
	}

	// Plan route across graph LM1 -> LM17
	st1 := md.StationMap["LM1"]
	route, err := md.PlanFromPose(st1.X, st1.Y, "SELF_POSITION", "LM17")
	if err != nil {
		t.Fatalf("PlanFromPose LM1->LM17 failed: %v", err)
	}
	if len(route.StationIDs) < 2 {
		t.Fatalf("expected multi-station path, got %v", route.StationIDs)
	}
	if route.StationIDs[0] != "LM1" || route.StationIDs[len(route.StationIDs)-1] != "LM17" {
		t.Fatalf("unexpected start/end stations: %v", route.StationIDs)
	}
	if route.TotalLength <= 1.0 {
		t.Fatalf("expected route length > 1m, got %.3f", route.TotalLength)
	}

	// Verify trajectory endpoints match stations
	endX, endY, _ := route.SampleAtDistance(route.TotalLength)
	st17 := md.StationMap["LM17"]
	if math.Hypot(endX-st17.X, endY-st17.Y) > 0.05 {
		t.Fatalf("route end (%.3f,%.3f) does not match LM17 (%.3f,%.3f)", endX, endY, st17.X, st17.Y)
	}

	// Verify raycast hits at least one wall around LM1
	hits := 0
	for deg := 0; deg < 360; deg += 10 {
		if _, ok := md.Grid.Raycast(st1.X, st1.Y, float64(deg)*math.Pi/180.0, 20.0); ok {
			hits++
		}
	}
	if hits == 0 {
		t.Fatalf("expected occupancy grid raycast to hit walls from LM1")
	}

	// Also verify anhtu_test loads cleanly
	if _, err := store.LoadOrSwitch("anhtu_test"); err != nil {
		t.Fatalf("LoadOrSwitch anhtu_test failed: %v", err)
	}
}
