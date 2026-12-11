package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// SimulatorConfig holds runtime settings for the S7 server, web UI, and PLC simulation loop.
type SimulatorConfig struct {
	S7  S7Config  `yaml:"s7"`
	Web WebConfig `yaml:"web"`
	PLC PLCConfig `yaml:"plc"`
}

// S7Config configures the simulated Siemens S7comm TCP server.
type S7Config struct {
	ListenAddr      string `yaml:"listen_addr"`
	FallbackAddr    string `yaml:"fallback_addr"`
	DBNumber        int    `yaml:"db_number"`
	DBSizeBytes     int    `yaml:"db_size_bytes"`
	EnforceReadOnly bool   `yaml:"enforce_read_only"`
}

// WebConfig configures the HTTP/WebSocket dashboard server.
type WebConfig struct {
	ListenAddr string `yaml:"listen_addr"`
}

// PLCConfig configures cycle timing, speeds, pulse widths, and interlock behavior.
type PLCConfig struct {
	ScanIntervalMS       int     `yaml:"scan_interval_ms"`
	TimeScale            float64 `yaml:"time_scale"`
	ClockHalfPeriodMS    int     `yaml:"clock_half_period_ms"`
	ClockTimeoutMS       int     `yaml:"clock_timeout_ms"`
	ClockWatchdogMode    string  `yaml:"clock_watchdog_mode"`
	AckPulseMS           int     `yaml:"ack_pulse_ms"`
	DonePulseMS          int     `yaml:"done_pulse_ms"`
	LoadingDonePulseMS   int     `yaml:"loading_done_pulse_ms"`
	PortWarningPulseMS   int     `yaml:"port_warning_pulse_ms"`
	CraneLoadTimeMS      int     `yaml:"crane_load_time_ms"`
	CraneUnloadTimeMS    int     `yaml:"crane_unload_time_ms"`
	GantrySpeedMMPerSec  float64 `yaml:"gantry_speed_mm_per_sec"`
	LifterSpeedMMPerSec  float64 `yaml:"lifter_speed_mm_per_sec"`
	StrictInventoryCheck bool    `yaml:"strict_inventory_check"`
}

// SignalDef describes a single PLC tag and its DB address mapping.
type SignalDef struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Group       string `json:"group"`
	DataType    string `json:"data_type"`
	ByteOffset  int    `json:"byte_offset"`
	BitOffset   int    `json:"bit_offset"`
	MaxRow      int    `json:"max_row,omitempty"`
	MaxLevel    int    `json:"max_level,omitempty"`
	Address     string `json:"address"`
	Access      string `json:"access"`
	Description string `json:"description"`
}

// DBLayout defines the complete DB1 signal catalog and gateway write boundary.
type DBLayout struct {
	DBNumber                int         `json:"db_number"`
	MinSizeBytes            int         `json:"min_size_bytes"`
	GatewayWritableEndByte  int         `json:"gateway_writable_end_byte"`
	Signals                 []SignalDef `json:"signals"`
}

// CellCoord identifies a 1-based warehouse rack slot.
type CellCoord struct {
	Row   int `json:"row"`
	Rack  int `json:"rack"`
	Level int `json:"level"`
}

// PortInit defines initial sensor state at Infeed and Outfeed ports.
type PortInit struct {
	InfeedRackPresent     bool `json:"infeed_rack_present"`
	InfeedProductPresent  bool `json:"infeed_product_present"`
	OutfeedRackPresent    bool `json:"outfeed_rack_present"`
	OutfeedProductPresent bool `json:"outfeed_product_present"`
}

// WarehouseLayout holds Group III rack geometry and initial inventory.
type WarehouseLayout struct {
	NumberRow            int         `json:"number_row"`
	NumberLevel          int         `json:"number_level"`
	PositonRackInfeed    int32       `json:"positon_rack_infeed"`
	PositonRackOutfeed   int32       `json:"positon_rack_outfeed"`
	InfeedLevelZ         int32       `json:"infeed_level_z"`
	OutfeedLevelZ        int32       `json:"outfeed_level_z"`
	ClearanceZ           int32       `json:"clearance_z"` // 0 = đỉnh vượt ngưỡng trên cùng
	HomeY                *int32      `json:"home_y,omitempty"`
	HomeZ                int32       `json:"home_z"`
	AisleOffsetY         int32       `json:"aisle_offset_y"` // Khoảng cách từ khe lối đi vào ô kệ/cổng (mặc định 500mm)
	ToleranceY           int32       `json:"tolerance_y"`
	ToleranceZ           int32       `json:"tolerance_z"`
	PositonRackStorage   [][]int32   `json:"positon_rack_storage"`
	PositonLevelStorage  []int32     `json:"positon_level_storage"`
	InitialPorts         PortInit    `json:"initial_ports"`
	InitialOccupiedCells []CellCoord `json:"initial_occupied_cells"`
}

// EffectiveClearanceZ returns the top clearance Z coordinate (0 mm = top of mast).
func (w WarehouseLayout) EffectiveClearanceZ() int32 {
	if w.ClearanceZ < 0 {
		return 0
	}
	return w.ClearanceZ
}

// EffectiveAisleOffsetY returns the horizontal offset (mm) between an aisle and its adjacent rack or port slot.
func (w WarehouseLayout) EffectiveAisleOffsetY() int32 {
	if w.AisleOffsetY > 0 {
		return w.AisleOffsetY
	}
	return 500
}

// EffectiveHome returns the idle Home (Y, Z) coordinates (default 0, 0).
func (w WarehouseLayout) EffectiveHome() (int32, int32) {
	var hy int32
	if w.HomeY != nil {
		hy = *w.HomeY
	}
	return hy, w.HomeZ
}

// InfeedAisleY returns the aisle Y position directly adjacent to the Infeed port.
func (w WarehouseLayout) InfeedAisleY() int32 {
	return w.PositonRackInfeed + w.EffectiveAisleOffsetY()
}

// OutfeedAisleY returns the aisle Y position directly adjacent to the Outfeed port.
func (w WarehouseLayout) OutfeedAisleY() int32 {
	return w.PositonRackOutfeed - w.EffectiveAisleOffsetY()
}

// RackAisleY returns the aisle Y position serving 1-based (row, rack).
// Rack 1 (left) is served from the aisle on its left; Rack 2 (right) is served from the aisle on its right.
func (w WarehouseLayout) RackAisleY(row, rack int) (int32, bool) {
	if row < 1 || row > len(w.PositonRackStorage) || (rack != 1 && rack != 2) {
		return 0, false
	}
	slotY := w.PositonRackStorage[row-1][rack-1]
	off := w.EffectiveAisleOffsetY()
	if rack == 1 {
		return slotY - off, true
	}
	return slotY + off, true
}

// SlotExitAisleY reports whether curY is currently inside a port/rack slot rather than an aisle,
// and returns the nearest safe aisle Y to retreat horizontally to before lifting Z.
func (w WarehouseLayout) SlotExitAisleY(curY, tolY int32) (bool, int32) {
	inAisle := w.InfeedAisleY()
	if curY < inAisle-tolY {
		return true, inAisle
	}
	outAisle := w.OutfeedAisleY()
	if curY > outAisle+tolY {
		return true, outAisle
	}
	off := w.EffectiveAisleOffsetY()
	for _, row := range w.PositonRackStorage {
		if len(row) != 2 {
			continue
		}
		slotL, slotR := row[0], row[1]
		aisleL := slotL - off
		aisleR := slotR + off
		if curY > aisleL+tolY && curY <= slotL+tolY {
			return true, aisleL
		}
		if curY >= slotR-tolY && curY < aisleR-tolY {
			return true, aisleR
		}
		if curY > slotL+tolY && curY < slotR-tolY {
			if curY-slotL <= slotR-curY {
				return true, aisleL
			}
			return true, aisleR
		}
	}
	return false, curY
}

// FaultBitInfo describes a single bit inside an Error_W* or Warning_W* word.
type FaultBitInfo struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

// FaultCatalog maps error and warning word names -> bit index string -> description.
type FaultCatalog struct {
	Note     string                             `json:"note"`
	Errors   map[string]map[string]FaultBitInfo `json:"errors"`
	Warnings map[string]map[string]FaultBitInfo `json:"warnings"`
}

// Bundle groups all loaded configuration artifacts for the simulator.
type Bundle struct {
	Simulator SimulatorConfig
	Layout    DBLayout
	Warehouse WarehouseLayout
	Faults    FaultCatalog
	ConfigDir string
}

// LoadBundle loads and validates all config files from configDir.
func LoadBundle(configDir string) (*Bundle, error) {
	b := &Bundle{ConfigDir: configDir}
	if err := loadYAML(filepath.Join(configDir, "simulator.yaml"), &b.Simulator); err != nil {
		return nil, fmt.Errorf("load simulator.yaml: %w", err)
	}
	if err := loadJSON(filepath.Join(configDir, "db1_layout.json"), &b.Layout); err != nil {
		return nil, fmt.Errorf("load db1_layout.json: %w", err)
	}
	if err := loadJSON(filepath.Join(configDir, "warehouse_layout.json"), &b.Warehouse); err != nil {
		return nil, fmt.Errorf("load warehouse_layout.json: %w", err)
	}
	if err := loadJSON(filepath.Join(configDir, "fault_codes.json"), &b.Faults); err != nil {
		return nil, fmt.Errorf("load fault_codes.json: %w", err)
	}
	applyDefaults(&b.Simulator)
	if err := validateWarehouse(&b.Warehouse); err != nil {
		return nil, err
	}
	return b, nil
}

func loadYAML(path string, out any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return yaml.Unmarshal(raw, out)
}

func loadJSON(path string, out any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func applyDefaults(cfg *SimulatorConfig) {
	if cfg.S7.DBNumber <= 0 {
		cfg.S7.DBNumber = 999
	}
	if cfg.S7.DBSizeBytes < 300 {
		cfg.S7.DBSizeBytes = 512
	}
	if cfg.PLC.ScanIntervalMS <= 0 {
		cfg.PLC.ScanIntervalMS = 50
	}
	if cfg.PLC.TimeScale <= 0 {
		cfg.PLC.TimeScale = 1.0
	}
	if cfg.PLC.ClockHalfPeriodMS <= 0 {
		cfg.PLC.ClockHalfPeriodMS = 500
	}
	if cfg.PLC.ClockTimeoutMS <= 0 {
		cfg.PLC.ClockTimeoutMS = 1500
	}
	if cfg.PLC.ClockWatchdogMode == "" {
		cfg.PLC.ClockWatchdogMode = "monitor"
	}
	if cfg.PLC.AckPulseMS <= 0 {
		cfg.PLC.AckPulseMS = 3000
	}
	if cfg.PLC.DonePulseMS <= 0 {
		cfg.PLC.DonePulseMS = 3000
	}
	if cfg.PLC.LoadingDonePulseMS <= 0 {
		cfg.PLC.LoadingDonePulseMS = 3000
	}
	if cfg.PLC.PortWarningPulseMS <= 0 {
		cfg.PLC.PortWarningPulseMS = 2000
	}
	if cfg.PLC.GantrySpeedMMPerSec <= 0 {
		cfg.PLC.GantrySpeedMMPerSec = 1500
	}
	if cfg.PLC.LifterSpeedMMPerSec <= 0 {
		cfg.PLC.LifterSpeedMMPerSec = 800
	}
}

func validateWarehouse(w *WarehouseLayout) error {
	if w.NumberRow <= 0 || w.NumberLevel <= 0 {
		return fmt.Errorf("invalid warehouse dimensions: rows=%d levels=%d", w.NumberRow, w.NumberLevel)
	}
	if len(w.PositonRackStorage) != w.NumberRow {
		return fmt.Errorf("positon_rack_storage row count %d != number_row %d", len(w.PositonRackStorage), w.NumberRow)
	}
	for i, row := range w.PositonRackStorage {
		if len(row) != 2 {
			return fmt.Errorf("positon_rack_storage[%d] must have 2 sides (left/right), got %d", i+1, len(row))
		}
	}
	if len(w.PositonLevelStorage) != w.NumberLevel {
		return fmt.Errorf("positon_level_storage count %d != number_level %d", len(w.PositonLevelStorage), w.NumberLevel)
	}
	return nil
}
