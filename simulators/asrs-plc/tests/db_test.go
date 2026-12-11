package tests

import (
	"encoding/binary"
	"path/filepath"
	"testing"

	"plc-simulator/internal/config"
	"plc-simulator/internal/db"
)

func loadTestConfig(t *testing.T) *config.Bundle {
	t.Helper()
	b, err := config.LoadBundle(filepath.Join("..", "config"))
	if err != nil {
		t.Fatalf("LoadBundle failed: %v", err)
	}
	return b
}

func TestDB1LayoutAndGeometryEncoding(t *testing.T) {
	b := loadTestConfig(t)
	if got := len(b.Layout.Signals); got != 69 {
		t.Fatalf("expected 69 signals in db1_layout.json, got %d", got)
	}

	mem, err := db.NewMemory(b.Layout, b.Warehouse, b.Simulator.S7.DBSizeBytes)
	if err != nil {
		t.Fatalf("NewMemory failed: %v", err)
	}

	if got := mem.GetInt("number_row"); got != int16(b.Warehouse.NumberRow) {
		t.Fatalf("Number_Row = %d, want %d", got, b.Warehouse.NumberRow)
	}
	if got := mem.GetInt("number_level"); got != int16(b.Warehouse.NumberLevel) {
		t.Fatalf("Number_Level = %d, want %d", got, b.Warehouse.NumberLevel)
	}
	if got := mem.GetDInt("positon_rack_outfeed"); got != b.Warehouse.PositonRackOutfeed {
		t.Fatalf("Positon_Rack_Outfeed = %d, want %d", got, b.Warehouse.PositonRackOutfeed)
	}
	if got := mem.GetDInt("tolerance_y"); got != b.Warehouse.ToleranceY {
		t.Fatalf("Tolerance_Y = %d, want %d", got, b.Warehouse.ToleranceY)
	}

	// Verify Big-Endian array lookup for Row 3, Rack 2 (Right).
	y32, err := mem.GetRackStorageCoord(3, 2)
	if err != nil {
		t.Fatalf("GetRackStorageCoord(3,2) failed: %v", err)
	}
	if y32 != b.Warehouse.PositonRackStorage[2][1] {
		t.Fatalf("Positon_Rack_Storage[3,2] = %d, want %d", y32, b.Warehouse.PositonRackStorage[2][1])
	}

	// Verify raw Big-Endian bytes at DB999.DBD42 + ((3-1)*2 + (2-1))*4 = byte 62.
	raw := mem.RawSlice(62, 66)
	if got := int32(binary.BigEndian.Uint32(raw)); got != y32 {
		t.Fatalf("raw DB999 bytes at 62..66 = %d, want %d", got, y32)
	}

	if err := mem.SetReal("voltage_l1_n", 221.5); err != nil {
		t.Fatalf("SetReal failed: %v", err)
	}
	if got := mem.GetReal("voltage_l1_n"); got != 221.5 {
		t.Fatalf("voltage_l1_n = %v, want 221.5", got)
	}

	// Verify Word bit manipulation on Error_W1 and Lookup by exact Vietnamese/table name.
	if err := mem.SetWordBit("Error_W1", 5, true); err != nil {
		t.Fatalf("SetWordBit failed: %v", err)
	}
	if got := mem.GetWord("error_w1"); got != (1 << 5) {
		t.Fatalf("Error_W1 = 0x%04x, want 0x%04x", got, 1<<5)
	}
	if err := mem.SetValue("Auto mode", true); err != nil {
		t.Fatalf("SetValue by signal name failed: %v", err)
	}
	if !mem.GetBool("auto_mode") {
		t.Fatalf("auto_mode expected true")
	}
}
