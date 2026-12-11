package db

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"plc-simulator/internal/config"
)

// SignalState represents a signal definition paired with its current decoded value.
type SignalState struct {
	config.SignalDef
	Value any `json:"value"`
}

// Memory holds the thread-safe DB1 byte buffer and signal metadata index.
type Memory struct {
	mu      sync.RWMutex
	data    []byte
	layout  config.DBLayout
	byID    map[string]config.SignalDef
	byName  map[string]config.SignalDef
	numRow  int
	numLvl  int
}

// NewMemory creates and validates a DB1 Memory block from the layout and warehouse dimensions.
func NewMemory(layout config.DBLayout, wh config.WarehouseLayout, dbSizeBytes int) (*Memory, error) {
	if dbSizeBytes < layout.MinSizeBytes {
		dbSizeBytes = layout.MinSizeBytes
	}
	m := &Memory{
		data:   make([]byte, dbSizeBytes),
		layout: layout,
		byID:   make(map[string]config.SignalDef, len(layout.Signals)),
		byName: make(map[string]config.SignalDef, len(layout.Signals)),
		numRow: wh.NumberRow,
		numLvl: wh.NumberLevel,
	}

	usedBits := make(map[string]string)
	for _, sig := range layout.Signals {
		if sig.ID == "" || sig.Name == "" {
			return nil, fmt.Errorf("signal missing id or name: %+v", sig)
		}
		if _, dup := m.byID[sig.ID]; dup {
			return nil, fmt.Errorf("duplicate signal id: %s", sig.ID)
		}
		if _, dup := m.byName[sig.Name]; dup {
			return nil, fmt.Errorf("duplicate signal name: %s", sig.Name)
		}
		span, err := m.signalByteSpan(sig)
		if err != nil {
			return nil, err
		}
		if sig.ByteOffset < 0 || sig.ByteOffset+span > len(m.data) {
			return nil, fmt.Errorf("signal %s out of DB1 bounds (offset=%d, span=%d, dbSize=%d)", sig.Name, sig.ByteOffset, span, len(m.data))
		}
		if sig.DataType == "Bool" {
			if sig.BitOffset < 0 || sig.BitOffset > 7 {
				return nil, fmt.Errorf("signal %s invalid bit offset %d", sig.Name, sig.BitOffset)
			}
			key := fmt.Sprintf("%d.%d", sig.ByteOffset, sig.BitOffset)
			if prev, exists := usedBits[key]; exists {
				return nil, fmt.Errorf("bit collision at %s between %s and %s", key, prev, sig.Name)
			}
			usedBits[key] = sig.Name
		} else {
			for b := sig.ByteOffset; b < sig.ByteOffset+span; b++ {
				for bit := 0; bit < 8; bit++ {
					key := fmt.Sprintf("%d.%d", b, bit)
					if prev, exists := usedBits[key]; exists {
						return nil, fmt.Errorf("byte collision at byte %d between %s and %s", b, prev, sig.Name)
					}
					usedBits[key] = sig.Name
				}
			}
		}
		m.byID[sig.ID] = sig
		m.byName[sig.Name] = sig
	}

	m.InitWarehouse(wh)
	return m, nil
}

func (m *Memory) signalByteSpan(sig config.SignalDef) (int, error) {
	switch sig.DataType {
	case "Bool":
		return 1, nil
	case "Int", "Word":
		return 2, nil
	case "DInt", "Real":
		return 4, nil
	case "Array2D[DInt]":
		rows := m.numRow
		if sig.MaxRow > rows {
			rows = sig.MaxRow
		}
		return rows * 2 * 4, nil
	case "Array1D[DInt]":
		lvls := m.numLvl
		if sig.MaxLevel > lvls {
			lvls = sig.MaxLevel
		}
		return lvls * 4, nil
	default:
		return 0, fmt.Errorf("unsupported data type %q on signal %s", sig.DataType, sig.Name)
	}
}

// InitWarehouse populates Group III geometry values and initial port sensors into DB1.
func (m *Memory) InitWarehouse(wh config.WarehouseLayout) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.numRow = wh.NumberRow
	m.numLvl = wh.NumberLevel

	_ = m.setIntLocked("number_row", int16(wh.NumberRow))
	_ = m.setIntLocked("number_level", int16(wh.NumberLevel))
	_ = m.setDIntLocked("positon_rack_infeed", wh.PositonRackInfeed)
	_ = m.setDIntLocked("positon_rack_outfeed", wh.PositonRackOutfeed)
	_ = m.setDIntLocked("tolerance_y", wh.ToleranceY)
	_ = m.setDIntLocked("tolerance_z", wh.ToleranceZ)

	if sig, ok := m.byID["positon_rack_storage"]; ok {
		for r := 0; r < wh.NumberRow; r++ {
			for side := 0; side < 2; side++ {
				off := sig.ByteOffset + (r*2+side)*4
				binary.BigEndian.PutUint32(m.data[off:off+4], uint32(wh.PositonRackStorage[r][side]))
			}
		}
	}
	if sig, ok := m.byID["positon_level_storage"]; ok {
		for lvl := 0; lvl < wh.NumberLevel; lvl++ {
			off := sig.ByteOffset + lvl*4
			binary.BigEndian.PutUint32(m.data[off:off+4], uint32(wh.PositonLevelStorage[lvl]))
		}
	}

	_ = m.setBoolLocked("infeed_rack_present", wh.InitialPorts.InfeedRackPresent)
	_ = m.setBoolLocked("infeed_product_present", wh.InitialPorts.InfeedProductPresent)
	_ = m.setBoolLocked("outfeed_rack_present", wh.InitialPorts.OutfeedRackPresent)
	_ = m.setBoolLocked("outfeed_product_present", wh.InitialPorts.OutfeedProductPresent)
}

// Size returns total DB1 byte capacity.
func (m *Memory) Size() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.data)
}

// GatewayWritableEndByte returns the exclusive end byte offset writable by S7 clients.
func (m *Memory) GatewayWritableEndByte() int {
	return m.layout.GatewayWritableEndByte
}

// Layout returns a copy of the configured DB1 layout.
func (m *Memory) Layout() config.DBLayout {
	return m.layout
}

// Lookup finds a signal definition by ID or exact Name (case-insensitive fallback on name).
func (m *Memory) Lookup(nameOrID string) (config.SignalDef, bool) {
	if s, ok := m.byID[nameOrID]; ok {
		return s, true
	}
	if s, ok := m.byName[nameOrID]; ok {
		return s, true
	}
	trimmed := strings.TrimSpace(nameOrID)
	for _, s := range m.layout.Signals {
		if strings.EqualFold(s.ID, trimmed) || strings.EqualFold(s.Name, trimmed) {
			return s, true
		}
	}
	return config.SignalDef{}, false
}

// RawSlice returns a safe copy of bytes in [start, end).
func (m *Memory) RawSlice(start, end int) []byte {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if start < 0 {
		start = 0
	}
	if end > len(m.data) {
		end = len(m.data)
	}
	if start >= end {
		return nil
	}
	out := make([]byte, end-start)
	copy(out, m.data[start:end])
	return out
}

// ApplyRange overwrites bytes starting at start from src.
func (m *Memory) ApplyRange(start int, src []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if start < 0 || start+len(src) > len(m.data) {
		return
	}
	copy(m.data[start:start+len(src)], src)
}

func (m *Memory) getBoolLocked(key string) (bool, error) {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return false, fmt.Errorf("unknown bool signal %q", key)
	}
	if sig.DataType != "Bool" {
		return false, fmt.Errorf("signal %q is %s, not Bool", key, sig.DataType)
	}
	return (m.data[sig.ByteOffset] & (1 << sig.BitOffset)) != 0, nil
}

func (m *Memory) setBoolLocked(key string, val bool) error {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return fmt.Errorf("unknown bool signal %q", key)
	}
	if sig.DataType != "Bool" {
		return fmt.Errorf("signal %q is %s, not Bool", key, sig.DataType)
	}
	mask := byte(1 << sig.BitOffset)
	if val {
		m.data[sig.ByteOffset] |= mask
	} else {
		m.data[sig.ByteOffset] &^= mask
	}
	return nil
}

func (m *Memory) getIntLocked(key string) (int16, error) {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return 0, fmt.Errorf("unknown int signal %q", key)
	}
	if sig.DataType != "Int" {
		return 0, fmt.Errorf("signal %q is %s, not Int", key, sig.DataType)
	}
	return int16(binary.BigEndian.Uint16(m.data[sig.ByteOffset : sig.ByteOffset+2])), nil
}

func (m *Memory) setIntLocked(key string, val int16) error {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return fmt.Errorf("unknown int signal %q", key)
	}
	if sig.DataType != "Int" {
		return fmt.Errorf("signal %q is %s, not Int", key, sig.DataType)
	}
	binary.BigEndian.PutUint16(m.data[sig.ByteOffset:sig.ByteOffset+2], uint16(val))
	return nil
}

func (m *Memory) getDIntLocked(key string) (int32, error) {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return 0, fmt.Errorf("unknown dint signal %q", key)
	}
	if sig.DataType != "DInt" {
		return 0, fmt.Errorf("signal %q is %s, not DInt", key, sig.DataType)
	}
	return int32(binary.BigEndian.Uint32(m.data[sig.ByteOffset : sig.ByteOffset+4])), nil
}

func (m *Memory) setDIntLocked(key string, val int32) error {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return fmt.Errorf("unknown dint signal %q", key)
	}
	if sig.DataType != "DInt" {
		return fmt.Errorf("signal %q is %s, not DInt", key, sig.DataType)
	}
	binary.BigEndian.PutUint32(m.data[sig.ByteOffset:sig.ByteOffset+4], uint32(val))
	return nil
}

func (m *Memory) getWordLocked(key string) (uint16, error) {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return 0, fmt.Errorf("unknown word signal %q", key)
	}
	if sig.DataType != "Word" {
		return 0, fmt.Errorf("signal %q is %s, not Word", key, sig.DataType)
	}
	return binary.BigEndian.Uint16(m.data[sig.ByteOffset : sig.ByteOffset+2]), nil
}

func (m *Memory) setWordLocked(key string, val uint16) error {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return fmt.Errorf("unknown word signal %q", key)
	}
	if sig.DataType != "Word" {
		return fmt.Errorf("signal %q is %s, not Word", key, sig.DataType)
	}
	binary.BigEndian.PutUint16(m.data[sig.ByteOffset:sig.ByteOffset+2], val)
	return nil
}

func (m *Memory) getRealLocked(key string) (float32, error) {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return 0, fmt.Errorf("unknown real signal %q", key)
	}
	if sig.DataType != "Real" {
		return 0, fmt.Errorf("signal %q is %s, not Real", key, sig.DataType)
	}
	return math.Float32frombits(binary.BigEndian.Uint32(m.data[sig.ByteOffset : sig.ByteOffset+4])), nil
}

func (m *Memory) setRealLocked(key string, val float32) error {
	sig, ok := m.lookupLocked(key)
	if !ok {
		return fmt.Errorf("unknown real signal %q", key)
	}
	if sig.DataType != "Real" {
		return fmt.Errorf("signal %q is %s, not Real", key, sig.DataType)
	}
	binary.BigEndian.PutUint32(m.data[sig.ByteOffset:sig.ByteOffset+4], math.Float32bits(val))
	return nil
}

func (m *Memory) lookupLocked(key string) (config.SignalDef, bool) {
	if s, ok := m.byID[key]; ok {
		return s, true
	}
	if s, ok := m.byName[key]; ok {
		return s, true
	}
	return config.SignalDef{}, false
}

// GetBool reads a Bool signal.
func (m *Memory) GetBool(key string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, _ := m.getBoolLocked(key)
	return v
}

// SetBool writes a Bool signal.
func (m *Memory) SetBool(key string, val bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setBoolLocked(key, val)
}

// GetInt reads an Int signal.
func (m *Memory) GetInt(key string) int16 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, _ := m.getIntLocked(key)
	return v
}

// SetInt writes an Int signal.
func (m *Memory) SetInt(key string, val int16) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setIntLocked(key, val)
}

// GetDInt reads a DInt signal.
func (m *Memory) GetDInt(key string) int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, _ := m.getDIntLocked(key)
	return v
}

// SetDInt writes a DInt signal.
func (m *Memory) SetDInt(key string, val int32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setDIntLocked(key, val)
}

// GetWord reads a Word signal.
func (m *Memory) GetWord(key string) uint16 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, _ := m.getWordLocked(key)
	return v
}

// SetWord writes a Word signal.
func (m *Memory) SetWord(key string, val uint16) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setWordLocked(key, val)
}

// GetReal reads a 32-bit IEEE-754 float (Real) signal.
func (m *Memory) GetReal(key string) float32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, _ := m.getRealLocked(key)
	return v
}

// SetReal writes a 32-bit IEEE-754 float (Real) signal.
func (m *Memory) SetReal(key string, val float32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.setRealLocked(key, val)
}

// SetWordBit sets or clears bit (0..15) inside a Word signal.
func (m *Memory) SetWordBit(key string, bit int, on bool) error {
	if bit < 0 || bit > 15 {
		return fmt.Errorf("bit %d out of range 0..15", bit)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, err := m.getWordLocked(key)
	if err != nil {
		return err
	}
	mask := uint16(1 << bit)
	if on {
		cur |= mask
	} else {
		cur &^= mask
	}
	return m.setWordLocked(key, cur)
}

// GetRackStorageCoord returns the Y coordinate (mm) for 1-based (row, rack).
func (m *Memory) GetRackStorageCoord(row, rack int) (int32, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if row < 1 || row > m.numRow || (rack != 1 && rack != 2) {
		return 0, fmt.Errorf("rack coordinate out of range: row=%d rack=%d", row, rack)
	}
	sig, ok := m.byID["positon_rack_storage"]
	if !ok {
		return 0, fmt.Errorf("positon_rack_storage missing in layout")
	}
	off := sig.ByteOffset + ((row-1)*2+(rack-1))*4
	return int32(binary.BigEndian.Uint32(m.data[off : off+4])), nil
}

// GetLevelStorageCoord returns the Z coordinate (mm) for 1-based level.
func (m *Memory) GetLevelStorageCoord(level int) (int32, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if level < 1 || level > m.numLvl {
		return 0, fmt.Errorf("level coordinate out of range: level=%d", level)
	}
	sig, ok := m.byID["positon_level_storage"]
	if !ok {
		return 0, fmt.Errorf("positon_level_storage missing in layout")
	}
	off := sig.ByteOffset + (level-1)*4
	return int32(binary.BigEndian.Uint32(m.data[off : off+4])), nil
}

// GetValue reads any signal dynamically by name or ID.
func (m *Memory) GetValue(nameOrID string) (any, error) {
	sig, ok := m.Lookup(nameOrID)
	if !ok {
		return nil, fmt.Errorf("unknown signal %q", nameOrID)
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.decodeSignalLocked(sig), nil
}

// SetValue writes any scalar signal dynamically by name or ID.
func (m *Memory) SetValue(nameOrID string, raw any) error {
	sig, ok := m.Lookup(nameOrID)
	if !ok {
		return fmt.Errorf("unknown signal %q", nameOrID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	switch sig.DataType {
	case "Bool":
		v, err := toBool(raw)
		if err != nil {
			return err
		}
		return m.setBoolLocked(sig.ID, v)
	case "Int":
		v, err := toInt64(raw)
		if err != nil {
			return err
		}
		return m.setIntLocked(sig.ID, int16(v))
	case "DInt":
		v, err := toInt64(raw)
		if err != nil {
			return err
		}
		return m.setDIntLocked(sig.ID, int32(v))
	case "Word":
		v, err := toInt64(raw)
		if err != nil {
			return err
		}
		return m.setWordLocked(sig.ID, uint16(v))
	case "Real":
		v, err := toFloat64(raw)
		if err != nil {
			return err
		}
		return m.setRealLocked(sig.ID, float32(v))
	default:
		return fmt.Errorf("SetValue does not support array type %s", sig.DataType)
	}
}

// Snapshot returns all signals with their current decoded values in layout order.
func (m *Memory) Snapshot() []SignalState {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]SignalState, len(m.layout.Signals))
	for i, sig := range m.layout.Signals {
		out[i] = SignalState{
			SignalDef: sig,
			Value:     m.decodeSignalLocked(sig),
		}
	}
	return out
}

func (m *Memory) decodeSignalLocked(sig config.SignalDef) any {
	switch sig.DataType {
	case "Bool":
		return (m.data[sig.ByteOffset] & (1 << sig.BitOffset)) != 0
	case "Int":
		return int16(binary.BigEndian.Uint16(m.data[sig.ByteOffset : sig.ByteOffset+2]))
	case "DInt":
		return int32(binary.BigEndian.Uint32(m.data[sig.ByteOffset : sig.ByteOffset+4]))
	case "Word":
		return binary.BigEndian.Uint16(m.data[sig.ByteOffset : sig.ByteOffset+2])
	case "Real":
		return math.Float32frombits(binary.BigEndian.Uint32(m.data[sig.ByteOffset : sig.ByteOffset+4]))
	case "Array2D[DInt]":
		rows := make([][]int32, m.numRow)
		for r := 0; r < m.numRow; r++ {
			leftOff := sig.ByteOffset + (r*2)*4
			rightOff := sig.ByteOffset + (r*2+1)*4
			rows[r] = []int32{
				int32(binary.BigEndian.Uint32(m.data[leftOff : leftOff+4])),
				int32(binary.BigEndian.Uint32(m.data[rightOff : rightOff+4])),
			}
		}
		return rows
	case "Array1D[DInt]":
		lvls := make([]int32, m.numLvl)
		for l := 0; l < m.numLvl; l++ {
			off := sig.ByteOffset + l*4
			lvls[l] = int32(binary.BigEndian.Uint32(m.data[off : off+4]))
		}
		return lvls
	default:
		return nil
	}
}

func toBool(v any) (bool, error) {
	switch t := v.(type) {
	case bool:
		return t, nil
	case int:
		return t != 0, nil
	case int64:
		return t != 0, nil
	case float64:
		return t != 0, nil
	case string:
		s := strings.TrimSpace(strings.ToLower(t))
		switch s {
		case "true", "1", "on", "yes":
			return true, nil
		case "false", "0", "off", "no":
			return false, nil
		}
	}
	return false, fmt.Errorf("cannot convert %T (%v) to Bool", v, v)
}

func toInt64(v any) (int64, error) {
	switch t := v.(type) {
	case int:
		return int64(t), nil
	case int16:
		return int64(t), nil
	case int32:
		return int64(t), nil
	case int64:
		return t, nil
	case uint16:
		return int64(t), nil
	case uint32:
		return int64(t), nil
	case float64:
		return int64(t), nil
	case bool:
		if t {
			return 1, nil
		}
		return 0, nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(t), 0, 64)
		if err != nil {
			return 0, fmt.Errorf("cannot parse %q as integer: %w", t, err)
		}
		return n, nil
	}
	return 0, fmt.Errorf("cannot convert %T (%v) to integer", v, v)
}

func toFloat64(v any) (float64, error) {
	switch t := v.(type) {
	case float32:
		return float64(t), nil
	case float64:
		return t, nil
	case int:
		return float64(t), nil
	case int16:
		return float64(t), nil
	case int32:
		return float64(t), nil
	case int64:
		return float64(t), nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return 0, fmt.Errorf("cannot parse %q as float: %w", t, err)
		}
		return f, nil
	}
	return 0, fmt.Errorf("cannot convert %T (%v) to float", v, v)
}
