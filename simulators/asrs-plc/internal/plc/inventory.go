package plc

import (
	"fmt"
	"sync"

	"plc-simulator/internal/config"
)

// CellState describes occupancy of a single warehouse slot.
type CellState struct {
	Row      int  `json:"row"`
	Rack     int  `json:"rack"`
	Level    int  `json:"level"`
	Occupied bool `json:"occupied"`
}

// Inventory tracks simulated product occupancy across all warehouse rack cells.
type Inventory struct {
	mu      sync.RWMutex
	numRow  int
	numLvl  int
	cells   map[string]bool
}

// NewInventory builds the virtual rack storage grid from warehouse config.
func NewInventory(wh config.WarehouseLayout) *Inventory {
	inv := &Inventory{
		numRow: wh.NumberRow,
		numLvl: wh.NumberLevel,
		cells:  make(map[string]bool),
	}
	for _, c := range wh.InitialOccupiedCells {
		_ = inv.SetOccupied(c.Row, c.Rack, c.Level, true)
	}
	return inv
}

func cellKey(row, rack, level int) string {
	return fmt.Sprintf("%d:%d:%d", row, rack, level)
}

func (inv *Inventory) validCoord(row, rack, level int) error {
	if row < 1 || row > inv.numRow {
		return fmt.Errorf("row %d out of range 1..%d", row, inv.numRow)
	}
	if rack != 1 && rack != 2 {
		return fmt.Errorf("rack %d must be 1 (left) or 2 (right)", rack)
	}
	if level < 1 || level > inv.numLvl {
		return fmt.Errorf("level %d out of range 1..%d", level, inv.numLvl)
	}
	return nil
}

// IsOccupied checks whether a warehouse slot currently holds a load.
func (inv *Inventory) IsOccupied(row, rack, level int) bool {
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	return inv.cells[cellKey(row, rack, level)]
}

// SetOccupied updates occupancy of a warehouse slot.
func (inv *Inventory) SetOccupied(row, rack, level int, occupied bool) error {
	if err := inv.validCoord(row, rack, level); err != nil {
		return err
	}
	inv.mu.Lock()
	defer inv.mu.Unlock()
	k := cellKey(row, rack, level)
	if occupied {
		inv.cells[k] = true
	} else {
		delete(inv.cells, k)
	}
	return nil
}

// Reset restores initial occupied cells from config.
func (inv *Inventory) Reset(wh config.WarehouseLayout) {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	inv.numRow = wh.NumberRow
	inv.numLvl = wh.NumberLevel
	inv.cells = make(map[string]bool)
	for _, c := range wh.InitialOccupiedCells {
		if inv.validCoord(c.Row, c.Rack, c.Level) == nil {
			inv.cells[cellKey(c.Row, c.Rack, c.Level)] = true
		}
	}
}

// Snapshot returns an ordered slice of all warehouse cells and their occupancy state.
func (inv *Inventory) Snapshot() []CellState {
	inv.mu.RLock()
	defer inv.mu.RUnlock()
	out := make([]CellState, 0, inv.numRow*2*inv.numLvl)
	for r := 1; r <= inv.numRow; r++ {
		for rack := 1; rack <= 2; rack++ {
			for l := 1; l <= inv.numLvl; l++ {
				out = append(out, CellState{
					Row:      r,
					Rack:     rack,
					Level:    l,
					Occupied: inv.cells[cellKey(r, rack, l)],
				})
			}
		}
	}
	return out
}
