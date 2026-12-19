package config

import (
	"bufio"
	"flag"
	"os"
	"strconv"
	"strings"
)

// Config holds all runtime parameters for a Virtual AMR instance.
type Config struct {
	RobotID         string
	RobotModel      string
	VehicleID       string
	AdvertisedIP    string
	MapsDir         string
	InitialMap      string
	InitialStation  string
	InitialBattery  float64
	AutoMotorEnable bool

	BindAddr       string
	PortOffset     int
	StatusPort     int
	ControlPort    int
	NavigationPort int
	ConfigPort     int
	OtherPort      int

	SlamUDPHost  string
	SlamUDPPort  int
	SlamStreamHz float64

	AdminPort int

	TickHz            int
	TimeScale         float64
	MaxLinearSpeed    float64
	MaxAngularSpeed   float64
	LinearAccel       float64
	AngularAccel      float64
	StationTolerance  float64
	StationHoldMs     int
	LidarBeams        int
	LidarMaxRange     float64
	LidarNoise        float64
	AutoObstacleBlock bool
	BlockDistance     float64
	SlowDistance      float64
}

// DefaultConfig returns sensible defaults ready for immediate testing.
func DefaultConfig() *Config {
	return &Config{
		RobotID:           "VAMR-001",
		RobotModel:        "AMR Seer SRC880 Virtual",
		VehicleID:         "VAMR-001",
		AdvertisedIP:      "127.0.0.1",
		MapsDir:           "./maps",
		InitialMap:        "rd0202",
		InitialStation:    "LM1",
		InitialBattery:    0.85,
		AutoMotorEnable:   true,
		BindAddr:          "0.0.0.0",
		PortOffset:        0,
		StatusPort:        19204,
		ControlPort:       19205,
		NavigationPort:    19206,
		ConfigPort:        19207,
		OtherPort:         19210,
		SlamUDPHost:       "",
		SlamUDPPort:       19301,
		SlamStreamHz:      5.0,
		AdminPort:         18080,
		TickHz:            50,
		TimeScale:         1.0,
		MaxLinearSpeed:    0.8,
		MaxAngularSpeed:   1.0,
		LinearAccel:       0.6,
		AngularAccel:      1.5,
		StationTolerance:  0.15,
		StationHoldMs:     300,
		LidarBeams:        360,
		LidarMaxRange:     20.0,
		LidarNoise:        0.005,
		AutoObstacleBlock: true,
		BlockDistance:     0.60,
		SlowDistance:      1.20,
	}
}

// Load parses optional .env file, environment variables, and CLI flags (flags override env).
func Load() *Config {
	loadDotEnv(".env")
	cfg := DefaultConfig()

	cfg.RobotID = envStr("ROBOT_ID", cfg.RobotID)
	cfg.RobotModel = envStr("ROBOT_MODEL", cfg.RobotModel)
	cfg.VehicleID = envStr("VEHICLE_ID", cfg.RobotID)
	cfg.AdvertisedIP = envStr("ROBOT_IP", cfg.AdvertisedIP)
	cfg.MapsDir = envStr("MAPS_DIR", cfg.MapsDir)
	cfg.InitialMap = envStr("INITIAL_MAP", cfg.InitialMap)
	cfg.InitialStation = envStr("INITIAL_STATION", cfg.InitialStation)
	cfg.InitialBattery = envFloat("INITIAL_BATTERY", cfg.InitialBattery)
	cfg.AutoMotorEnable = envBool("AUTO_MOTOR_ENABLE", cfg.AutoMotorEnable)

	cfg.BindAddr = envStr("BIND_ADDR", cfg.BindAddr)
	cfg.PortOffset = envInt("PORT_OFFSET", cfg.PortOffset)
	cfg.StatusPort = envInt("STATUS_PORT", cfg.StatusPort)
	cfg.ControlPort = envInt("CONTROL_PORT", cfg.ControlPort)
	cfg.NavigationPort = envInt("NAVIGATION_PORT", cfg.NavigationPort)
	cfg.ConfigPort = envInt("CONFIG_PORT", cfg.ConfigPort)
	cfg.OtherPort = envInt("OTHER_PORT", cfg.OtherPort)

	cfg.SlamUDPHost = envStr("SLAM_UDP_HOST", cfg.SlamUDPHost)
	cfg.SlamUDPPort = envInt("SLAM_UDP_PORT", cfg.SlamUDPPort)
	cfg.SlamStreamHz = envFloat("SLAM_STREAM_HZ", cfg.SlamStreamHz)

	cfg.AdminPort = envInt("ADMIN_PORT", cfg.AdminPort)

	cfg.TickHz = envInt("TICK_HZ", cfg.TickHz)
	cfg.TimeScale = envFloat("TIME_SCALE", cfg.TimeScale)
	cfg.MaxLinearSpeed = envFloat("MAX_LINEAR_SPEED", cfg.MaxLinearSpeed)
	cfg.MaxAngularSpeed = envFloat("MAX_ANGULAR_SPEED", cfg.MaxAngularSpeed)
	cfg.LinearAccel = envFloat("LINEAR_ACCEL", cfg.LinearAccel)
	cfg.AngularAccel = envFloat("ANGULAR_ACCEL", cfg.AngularAccel)
	cfg.StationTolerance = envFloat("STATION_TOLERANCE", cfg.StationTolerance)
	cfg.StationHoldMs = envInt("STATION_HOLD_MS", cfg.StationHoldMs)
	cfg.LidarBeams = envInt("LIDAR_BEAMS", cfg.LidarBeams)
	cfg.LidarMaxRange = envFloat("LIDAR_MAX_RANGE", cfg.LidarMaxRange)
	cfg.LidarNoise = envFloat("LIDAR_NOISE", cfg.LidarNoise)
	cfg.AutoObstacleBlock = envBool("AUTO_OBSTACLE_BLOCK", cfg.AutoObstacleBlock)
	cfg.BlockDistance = envFloat("BLOCK_DISTANCE", cfg.BlockDistance)
	cfg.SlowDistance = envFloat("SLOW_DISTANCE", cfg.SlowDistance)

	// CLI flags override environment variables
	flag.StringVar(&cfg.RobotID, "id", cfg.RobotID, "Robot ID")
	flag.StringVar(&cfg.RobotModel, "model", cfg.RobotModel, "Robot model name")
	flag.StringVar(&cfg.AdvertisedIP, "ip", cfg.AdvertisedIP, "Advertised robot IP")
	flag.StringVar(&cfg.MapsDir, "maps-dir", cfg.MapsDir, "Directory containing .json/.smap map files")
	flag.StringVar(&cfg.InitialMap, "map", cfg.InitialMap, "Initial map name (without .json) or path")
	flag.StringVar(&cfg.InitialStation, "station", cfg.InitialStation, "Initial station ID (e.g. LM1)")
	flag.Float64Var(&cfg.InitialBattery, "battery", cfg.InitialBattery, "Initial battery level [0..1]")
	flag.IntVar(&cfg.PortOffset, "port-offset", cfg.PortOffset, "Offset added to all robot TCP ports")
	flag.IntVar(&cfg.AdminPort, "admin-port", cfg.AdminPort, "HTTP Admin API & Web 2D Visualizer port")
	flag.Float64Var(&cfg.TimeScale, "time-scale", cfg.TimeScale, "Simulation speed multiplier")
	flag.StringVar(&cfg.SlamUDPHost, "slam-udp-host", cfg.SlamUDPHost, "Fixed UDP target host for SLAM packets (empty = auto)")
	flag.IntVar(&cfg.SlamUDPPort, "slam-udp-port", cfg.SlamUDPPort, "UDP target port for SLAM packets")
	flag.Parse()

	if cfg.PortOffset != 0 {
		cfg.StatusPort += cfg.PortOffset
		cfg.ControlPort += cfg.PortOffset
		cfg.NavigationPort += cfg.PortOffset
		cfg.ConfigPort += cfg.PortOffset
		cfg.OtherPort += cfg.PortOffset
	}
	if cfg.InitialBattery < 0 {
		cfg.InitialBattery = 0
	}
	if cfg.InitialBattery > 1 {
		cfg.InitialBattery = cfg.InitialBattery / 100.0
		if cfg.InitialBattery > 1 {
			cfg.InitialBattery = 1
		}
	}
	if cfg.TickHz <= 0 {
		cfg.TickHz = 50
	}
	if cfg.TimeScale <= 0 {
		cfg.TimeScale = 1.0
	}
	return cfg
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		val := strings.TrimSpace(line[idx+1:])
		val = strings.Trim(val, `"'`)
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
}

func envStr(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return n
		}
	}
	return def
}

func envFloat(key string, def float64) float64 {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return f
		}
	}
	return def
}

func envBool(key string, def bool) bool {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			return b
		}
	}
	return def
}
