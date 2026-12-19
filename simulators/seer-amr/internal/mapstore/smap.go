package mapstore

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Point2D represents a 2D coordinate in map meters.
type Point2D struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// Station represents a named station (advancedPointList) on the map.
type Station struct {
	ID        string  `json:"id"`
	Type      string  `json:"type"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Dir       float64 `json:"r"`
	IgnoreDir bool    `json:"ignore_dir"`
	Desc      string  `json:"desc"`
}

// Curve represents a directed motion curve (advancedCurveList) between two stations.
type Curve struct {
	ID          string    `json:"id"`
	ClassName   string    `json:"class_name"`
	From        string    `json:"from"`
	To          string    `json:"to"`
	P0          Point2D   `json:"p0"`
	P1          Point2D   `json:"p1"`
	P2          Point2D   `json:"p2"`
	P3          Point2D   `json:"p3"`
	Direction   int       `json:"direction"`  // 0=forward, 1=backward
	MoveStyle   int       `json:"move_style"` // 0=normal
	Length      float64   `json:"length"`
	Samples     []Point2D `json:"-"`
}

// Area represents a polygon region (advancedAreaList) on the map.
type Area struct {
	ID      string    `json:"id"`
	Class   string    `json:"class"`
	Polygon []Point2D `json:"polygon"`
}

// MapHeader holds metadata from the .smap header.
type MapHeader struct {
	MapType    string  `json:"mapType"`
	MapName    string  `json:"mapName"`
	MinPos     Point2D `json:"minPos"`
	MaxPos     Point2D `json:"maxPos"`
	Resolution float64 `json:"resolution"`
	Version    string  `json:"version"`
}

// MapFileMeta describes an available map file on disk.
type MapFileMeta struct {
	Name     string `json:"name"`
	Modified string `json:"modified"`
	Size     int64  `json:"size"`
}

// MapData is the compiled in-memory representation of an active .smap file.
type MapData struct {
	Name        string
	MD5         string
	RawJSON     []byte
	Header      MapHeader
	NormalPos   []Point2D
	Stations    []Station
	StationMap  map[string]Station
	Curves      []Curve
	Adj         map[string][]Curve // fromStation -> outgoing curves
	Areas       []Area
	Grid        *OccupancyGrid
}

// Store manages all available maps on disk and the currently loaded active map.
type Store struct {
	mu      sync.RWMutex
	mapsDir string
	active  *MapData
	cache   map[string]*MapData
}

// NewStore creates a map store backed by mapsDir.
func NewStore(mapsDir string) *Store {
	return &Store{
		mapsDir: mapsDir,
		cache:   make(map[string]*MapData),
	}
}

// LoadOrSwitch loads a map by name (e.g., "rd0202") or direct file path and makes it active.
func (s *Store) LoadOrSwitch(nameOrPath string) (*MapData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cleanName := strings.TrimSuffix(filepath.Base(nameOrPath), filepath.Ext(nameOrPath))
	if cached, ok := s.cache[cleanName]; ok {
		s.active = cached
		return cached, nil
	}

	fullPath := nameOrPath
	if _, err := os.Stat(fullPath); err != nil {
		candidates := []string{
			filepath.Join(s.mapsDir, nameOrPath),
			filepath.Join(s.mapsDir, cleanName+".json"),
			filepath.Join(s.mapsDir, cleanName+".smap"),
		}
		found := ""
		for _, c := range candidates {
			if st, statErr := os.Stat(c); statErr == nil && !st.IsDir() {
				found = c
				break
			}
		}
		if found == "" {
			return nil, fmt.Errorf("map %q not found in %s", nameOrPath, s.mapsDir)
		}
		fullPath = found
	}

	raw, err := os.ReadFile(fullPath)
	if err != nil {
		return nil, fmt.Errorf("read map file %s: %w", fullPath, err)
	}

	md, err := ParseSmap(raw, cleanName)
	if err != nil {
		return nil, err
	}

	s.cache[md.Name] = md
	s.active = md
	return md, nil
}

// SaveAndLoad persists an uploaded .smap JSON payload to mapsDir and activates it.
func (s *Store) SaveAndLoad(raw []byte) (*MapData, error) {
	md, err := ParseSmap(raw, fmt.Sprintf("uploaded_%d", time.Now().Unix()))
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.mapsDir != "" {
		if err := os.MkdirAll(s.mapsDir, 0o755); err != nil {
			return nil, fmt.Errorf("create maps dir: %w", err)
		}
		safeName := sanitizeFileName(md.Name)
		dest := filepath.Join(s.mapsDir, safeName+".json")
		if err := os.WriteFile(dest, raw, 0o644); err != nil {
			return nil, fmt.Errorf("save map file: %w", err)
		}
	}

	s.cache[md.Name] = md
	s.active = md
	return md, nil
}

// Active returns the currently active map (nil if none loaded).
func (s *Store) Active() *MapData {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.active
}

// ReadRawMap returns the raw JSON bytes for a map by name (for DownloadMap 4011).
func (s *Store) ReadRawMap(mapName string) ([]byte, error) {
	s.mu.RLock()
	clean := strings.TrimSuffix(filepath.Base(mapName), filepath.Ext(mapName))
	if md, ok := s.cache[clean]; ok {
		s.mu.RUnlock()
		return md.RawJSON, nil
	}
	dir := s.mapsDir
	s.mu.RUnlock()

	for _, ext := range []string{"", ".json", ".smap"} {
		p := filepath.Join(dir, clean+ext)
		if data, err := os.ReadFile(p); err == nil {
			return data, nil
		}
	}
	return nil, fmt.Errorf("map %q not found", mapName)
}

// ListMaps enumerates all .json/.smap files available in mapsDir (plus cached maps).
func (s *Store) ListMaps() ([]string, []MapFileMeta) {
	s.mu.RLock()
	dir := s.mapsDir
	cached := make(map[string]*MapData, len(s.cache))
	for k, v := range s.cache {
		cached[k] = v
	}
	s.mu.RUnlock()

	seen := make(map[string]MapFileMeta)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(e.Name()))
			if ext != ".json" && ext != ".smap" {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			name := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			seen[name] = MapFileMeta{
				Name:     name,
				Modified: info.ModTime().Format(time.RFC3339),
				Size:     info.Size(),
			}
		}
	}

	for name, md := range cached {
		if _, exists := seen[name]; !exists {
			seen[name] = MapFileMeta{
				Name:     name,
				Modified: time.Now().Format(time.RFC3339),
				Size:     int64(len(md.RawJSON)),
			}
		}
	}

	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)

	metas := make([]MapFileMeta, 0, len(names))
	for _, n := range names {
		metas = append(metas, seen[n])
	}
	return names, metas
}

// ParseSmap parses a SEER .smap JSON file (supporting both camelCase and snake_case keys).
func ParseSmap(raw []byte, fallbackName string) (*MapData, error) {
	var doc rawSmapDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("unmarshal smap json: %w", err)
	}

	header := MapHeader{
		MapType:    firstNonEmpty(doc.Header.MapType, doc.Header.MapTypeSnake, "2D-Map"),
		MapName:    firstNonEmpty(doc.Header.MapName, doc.Header.MapNameSnake, doc.MapNameTop, fallbackName),
		MinPos:     pickPoint(doc.Header.MinPos, doc.Header.MinPosSnake),
		MaxPos:     pickPoint(doc.Header.MaxPos, doc.Header.MaxPosSnake),
		Resolution: doc.Header.Resolution,
		Version:    firstNonEmpty(doc.Header.Version, "1.0.6"),
	}
	if header.Resolution <= 0 {
		header.Resolution = 0.02
	}

	// Parse stations
	stations := make([]Station, 0, len(doc.AdvancedPointList))
	stationMap := make(map[string]Station, len(doc.AdvancedPointList))
	for _, p := range doc.AdvancedPointList {
		id := firstNonEmpty(p.InstanceName, p.InstanceNameSnake)
		if id == "" {
			continue
		}
		st := Station{
			ID:        id,
			Type:      firstNonEmpty(p.ClassName, p.ClassNameSnake, "LocationMark"),
			X:         p.Pos.X,
			Y:         p.Pos.Y,
			Dir:       p.Dir,
			IgnoreDir: p.IgnoreDir || p.IgnoreDirSnake,
			Desc:      string(p.Desc),
		}
		stations = append(stations, st)
		stationMap[id] = st
	}

	// Parse curves & pre-sample Bezier trajectories
	curves := make([]Curve, 0, len(doc.AdvancedCurveList))
	adj := make(map[string][]Curve, len(stations))
	for _, c := range doc.AdvancedCurveList {
		from := firstNonEmpty(c.StartPos.InstanceName, c.StartPos.InstanceNameSnake)
		to := firstNonEmpty(c.EndPos.InstanceName, c.EndPos.InstanceNameSnake)
		if from == "" || to == "" {
			continue
		}
		p0 := c.StartPos.Pos
		p3 := c.EndPos.Pos
		if p0.X == 0 && p0.Y == 0 {
			if st, ok := stationMap[from]; ok {
				p0 = Point2D{X: st.X, Y: st.Y}
			}
		}
		if p3.X == 0 && p3.Y == 0 {
			if st, ok := stationMap[to]; ok {
				p3 = Point2D{X: st.X, Y: st.Y}
			}
		}

		p1 := pickPoint(c.ControlPos1, c.ControlPos1Snake)
		p2 := pickPoint(c.ControlPos2, c.ControlPos2Snake)
		// Fallback to straight line control points if absent
		if p1 == (Point2D{}) && p2 == (Point2D{}) {
			p1 = Point2D{X: p0.X + (p3.X-p0.X)/3.0, Y: p0.Y + (p3.Y-p0.Y)/3.0}
			p2 = Point2D{X: p0.X + 2.0*(p3.X-p0.X)/3.0, Y: p0.Y + 2.0*(p3.Y-p0.Y)/3.0}
		}

		direction := 0
		moveStyle := 0
		for _, prop := range c.Property {
			switch prop.Key {
			case "direction":
				if prop.Int32Value != nil {
					direction = int(*prop.Int32Value)
				} else if prop.Int32ValueSnake != nil {
					direction = int(*prop.Int32ValueSnake)
				}
			case "movestyle":
				if prop.Int32Value != nil {
					moveStyle = int(*prop.Int32Value)
				} else if prop.Int32ValueSnake != nil {
					moveStyle = int(*prop.Int32ValueSnake)
				}
			}
		}

		samples, length := SampleCubicBezier(p0, p1, p2, p3, 0.05)
		curve := Curve{
			ID:        firstNonEmpty(c.InstanceName, c.InstanceNameSnake, from+"-"+to),
			ClassName: firstNonEmpty(c.ClassName, c.ClassNameSnake, "DegenerateBezier"),
			From:      from,
			To:        to,
			P0:        p0,
			P1:        p1,
			P2:        p2,
			P3:        p3,
			Direction: direction,
			MoveStyle: moveStyle,
			Length:    length,
			Samples:   samples,
		}
		curves = append(curves, curve)
		adj[from] = append(adj[from], curve)
	}

	// Parse areas (optional)
	areas := make([]Area, 0, len(doc.AdvancedAreaList))
	for _, a := range doc.AdvancedAreaList {
		id := firstNonEmpty(a.InstanceName, a.InstanceNameSnake)
		poly := a.PosGroup
		if len(poly) == 0 {
			poly = a.PosGroupSnake
		}
		if id != "" && len(poly) >= 3 {
			areas = append(areas, Area{
				ID:      id,
				Class:   firstNonEmpty(a.ClassName, a.ClassNameSnake),
				Polygon: poly,
			})
		}
	}

	// Ensure bounds cover all points
	minPos, maxPos := computeBounds(header.MinPos, header.MaxPos, doc.NormalPosList, stations)
	header.MinPos = minPos
	header.MaxPos = maxPos

	grid := NewOccupancyGrid(minPos, maxPos, 0.05)
	grid.AddPoints(doc.NormalPosList)
	for _, ln := range doc.NormalLineList {
		grid.AddLine(pickPoint(ln.StartPos, ln.StartPosSnake), pickPoint(ln.EndPos, ln.EndPosSnake))
	}

	sum := md5.Sum(raw)
	return &MapData{
		Name:       header.MapName,
		MD5:        hex.EncodeToString(sum[:]),
		RawJSON:    raw,
		Header:     header,
		NormalPos:  doc.NormalPosList,
		Stations:   stations,
		StationMap: stationMap,
		Curves:     curves,
		Adj:        adj,
		Areas:      areas,
		Grid:       grid,
	}, nil
}

// NearestStation returns the closest station and its Euclidean distance to (x, y).
func (m *MapData) NearestStation(x, y float64) (Station, float64, bool) {
	if m == nil || len(m.Stations) == 0 {
		return Station{}, 0, false
	}
	bestIdx := 0
	bestDist := math.Hypot(m.Stations[0].X-x, m.Stations[0].Y-y)
	for i := 1; i < len(m.Stations); i++ {
		d := math.Hypot(m.Stations[i].X-x, m.Stations[i].Y-y)
		if d < bestDist {
			bestDist = d
			bestIdx = i
		}
	}
	return m.Stations[bestIdx], bestDist, true
}

// AreasContaining returns IDs of all polygon areas containing point (x, y).
func (m *MapData) AreasContaining(x, y float64) []string {
	if m == nil || len(m.Areas) == 0 {
		return []string{}
	}
	out := make([]string, 0)
	for _, a := range m.Areas {
		if pointInPolygon(x, y, a.Polygon) {
			out = append(out, a.ID)
		}
	}
	return out
}

func pointInPolygon(x, y float64, poly []Point2D) bool {
	inside := false
	j := len(poly) - 1
	for i := 0; i < len(poly); i++ {
		xi, yi := poly[i].X, poly[i].Y
		xj, yj := poly[j].X, poly[j].Y
		intersect := ((yi > y) != (yj > y)) && (x < (xj-xi)*(y-yi)/(yj-yi+1e-12)+xi)
		if intersect {
			inside = !inside
		}
		j = i
	}
	return inside
}

func computeBounds(hMin, hMax Point2D, pts []Point2D, stations []Station) (Point2D, Point2D) {
	minX, minY := hMin.X, hMin.Y
	maxX, maxY := hMax.X, hMax.Y
	init := (minX != 0 || minY != 0 || maxX != 0 || maxY != 0)
	expand := func(x, y float64) {
		if !init {
			minX, maxX = x, x
			minY, maxY = y, y
			init = true
			return
		}
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	for _, p := range pts {
		expand(p.X, p.Y)
	}
	for _, st := range stations {
		expand(st.X, st.Y)
	}
	if !init {
		return Point2D{X: -20, Y: -20}, Point2D{X: 20, Y: 20}
	}
	return Point2D{X: minX, Y: minY}, Point2D{X: maxX, Y: maxY}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func pickPoint(a, b Point2D) Point2D {
	if a.X != 0 || a.Y != 0 {
		return a
	}
	return b
}

func sanitizeFileName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "..", "_")
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	if name == "" {
		return "map"
	}
	return name
}

// Raw JSON unmarshaling types (supporting both camelCase and snake_case SEER maps).
type rawSmapDoc struct {
	MapNameTop        string          `json:"map_name"`
	Header            rawHeader       `json:"header"`
	NormalPosList     []Point2D       `json:"normalPosList"`
	NormalLineList    []rawLine       `json:"normalLineList"`
	AdvancedPointList []rawAdvPoint   `json:"advancedPointList"`
	AdvancedCurveList []rawAdvCurve   `json:"advancedCurveList"`
	AdvancedAreaList  []rawAdvArea    `json:"advancedAreaList"`
}

type rawHeader struct {
	MapType      string  `json:"mapType"`
	MapTypeSnake string  `json:"map_type"`
	MapName      string  `json:"mapName"`
	MapNameSnake string  `json:"map_name"`
	MinPos       Point2D `json:"minPos"`
	MinPosSnake  Point2D `json:"min_pos"`
	MaxPos       Point2D `json:"maxPos"`
	MaxPosSnake  Point2D `json:"max_pos"`
	Resolution   float64 `json:"resolution"`
	Version      string  `json:"version"`
}

type rawLine struct {
	StartPos      Point2D `json:"startPos"`
	StartPosSnake Point2D `json:"start_pos"`
	EndPos        Point2D `json:"endPos"`
	EndPosSnake   Point2D `json:"end_pos"`
}

type rawProp struct {
	Key             string `json:"key"`
	Type            string `json:"type"`
	Int32Value      *int32 `json:"int32Value"`
	Int32ValueSnake *int32 `json:"int32_value"`
}

type rawAdvPoint struct {
	ClassName         string          `json:"className"`
	ClassNameSnake    string          `json:"class_name"`
	InstanceName      string          `json:"instanceName"`
	InstanceNameSnake string          `json:"instance_name"`
	Pos               Point2D         `json:"pos"`
	Dir               float64         `json:"dir"`
	IgnoreDir         bool            `json:"ignoreDir"`
	IgnoreDirSnake    bool            `json:"ignore_dir"`
	Desc              json.RawMessage `json:"desc"`
}

type rawCurveEnd struct {
	InstanceName      string  `json:"instanceName"`
	InstanceNameSnake string  `json:"instance_name"`
	Pos               Point2D `json:"pos"`
}

type rawAdvCurve struct {
	ClassName         string      `json:"className"`
	ClassNameSnake    string      `json:"class_name"`
	InstanceName      string      `json:"instanceName"`
	InstanceNameSnake string      `json:"instance_name"`
	StartPos          rawCurveEnd `json:"startPos"`
	EndPos            rawCurveEnd `json:"endPos"`
	ControlPos1       Point2D     `json:"controlPos1"`
	ControlPos1Snake  Point2D     `json:"control_pos1"`
	ControlPos2       Point2D     `json:"controlPos2"`
	ControlPos2Snake  Point2D     `json:"control_pos2"`
	Property          []rawProp   `json:"property"`
}

type rawAdvArea struct {
	ClassName         string    `json:"className"`
	ClassNameSnake    string    `json:"class_name"`
	InstanceName      string    `json:"instanceName"`
	InstanceNameSnake string    `json:"instance_name"`
	PosGroup          []Point2D `json:"posGroup"`
	PosGroupSnake     []Point2D `json:"pos_group"`
}
