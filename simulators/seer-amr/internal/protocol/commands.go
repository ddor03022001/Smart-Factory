package protocol

// PortRole identifies which SEER TCP channel received a request.
type PortRole string

const (
	PortStatus     PortRole = "status"     // 19204
	PortControl    PortRole = "control"    // 19205
	PortNavigation PortRole = "navigation" // 19206
	PortConfig     PortRole = "config"     // 19207
	PortOther      PortRole = "other"      // 19210 (Other + Push)
)

// Command IDs (ReqID -> ResID = ReqID + 10000).
const (
	// Status API (19204)
	ReqInfo                  uint16 = 1000
	ReqOperation             uint16 = 1002 // Also CmdState
	ReqLocation              uint16 = 1004
	ReqSpeed                 uint16 = 1005
	ReqBlock                 uint16 = 1006
	ReqBattery               uint16 = 1007
	ReqLaser                 uint16 = 1009 // Also CmdRBLaserPointCloud
	ReqArea                  uint16 = 1011
	ReqEmergency             uint16 = 1012
	ReqIO                    uint16 = 1013
	ReqIMU                   uint16 = 1014
	ReqRFID                  uint16 = 1015
	ReqUltrasonic            uint16 = 1016
	ReqPGV                   uint16 = 1017
	ReqEncoder               uint16 = 1018
	ReqNavigationStatus      uint16 = 1020
	ReqLocalization          uint16 = 1021
	ReqMapStatus             uint16 = 1022
	ReqScanningStatus        uint16 = 1025
	ReqQueryRobotAlarmStatus uint16 = 1050
	ReqRobotStatusAll1       uint16 = 1100
	ReqRobotStatusAll2       uint16 = 1101
	ReqTaskStatus            uint16 = 1110
	ReqRobotStatusMap        uint16 = 1300
	ReqStationInfoCurrentMap uint16 = 1301

	// Control API (19205)
	ReqStopRobot      uint16 = 2000
	ReqRelocation     uint16 = 2002
	ReqCancelReloc    uint16 = 2004
	ReqOpenLoopMotion uint16 = 2010
	ReqSwitchMap      uint16 = 2022 // On Config port 19207 this is also used as CmdGetMap
	ReqLoadMap        uint16 = 2025

	// Navigation API (19206)
	ReqPauseNavigation      uint16 = 3001
	ReqResumeNavigate       uint16 = 3002
	ReqCancelNavigate       uint16 = 3003
	ReqPureFixedPath        uint16 = 3051
	ReqGetNavigatePath      uint16 = 3053
	ReqFixedDistance        uint16 = 3055
	ReqRotation             uint16 = 3056
	ReqCircularMotion       uint16 = 3058
	ReqDesignatedNavigation uint16 = 3066

	// Config API (19207)
	ReqPreemptControl uint16 = 4005
	ReqReleaseControl uint16 = 4006
	ReqClearAllError  uint16 = 4009
	ReqDownloadMap    uint16 = 4011

	// Other / Push API (19210)
	ReqSoftEmergency uint16 = 6004
	ReqStartSlam     uint16 = 6100
	ReqStopSlam      uint16 = 6101
	ReqMotorEnable   uint16 = 6201

	// Special ResID for SLAM stream
	ResSlamData uint16 = 17002
)

// ResponseID converts a ReqID to its corresponding SEER ResID (ReqID + 10000).
func ResponseID(reqID uint16) uint16 {
	return reqID + 10000
}

// CommandName returns a readable name for logging and diagnostics.
func CommandName(reqID uint16, role PortRole) string {
	if reqID == ReqSwitchMap && role == PortConfig {
		return "GetMap"
	}
	names := map[uint16]string{
		ReqInfo:                  "Info",
		ReqOperation:             "Operation/State",
		ReqLocation:              "Location",
		ReqSpeed:                 "Speed",
		ReqBlock:                 "Block",
		ReqBattery:               "Battery",
		ReqLaser:                 "Laser",
		ReqArea:                  "Area",
		ReqEmergency:             "Emergency",
		ReqIO:                    "IO",
		ReqIMU:                   "IMU",
		ReqRFID:                  "RFID",
		ReqUltrasonic:            "Ultrasonic",
		ReqPGV:                   "PGV",
		ReqEncoder:               "Encoder",
		ReqNavigationStatus:      "NavigationStatus",
		ReqLocalization:          "Localization",
		ReqMapStatus:             "MapStatus",
		ReqScanningStatus:        "ScanningStatus",
		ReqQueryRobotAlarmStatus: "QueryRobotAlarmStatus",
		ReqRobotStatusAll1:       "RobotStatusAll1",
		ReqRobotStatusAll2:       "RobotStatusAll2",
		ReqTaskStatus:            "TaskStatus",
		ReqRobotStatusMap:        "RobotStatusMap",
		ReqStationInfoCurrentMap: "StationInfoCurrentMap",
		ReqStopRobot:             "StopRobot",
		ReqRelocation:            "Relocation",
		ReqCancelReloc:           "CancelRelocation",
		ReqOpenLoopMotion:        "OpenLoopMotion",
		ReqSwitchMap:             "SwitchMap",
		ReqLoadMap:               "LoadMap",
		ReqPauseNavigation:       "PauseNavigation",
		ReqResumeNavigate:        "ResumeNavigate",
		ReqCancelNavigate:        "CancelNavigate",
		ReqPureFixedPath:         "PureFixedPath",
		ReqGetNavigatePath:       "GetNavigatePath",
		ReqFixedDistance:         "FixedDistance",
		ReqRotation:              "Rotation",
		ReqCircularMotion:        "CircularMotion",
		ReqDesignatedNavigation:  "DesignatedNavigation",
		ReqPreemptControl:        "PreemptControl",
		ReqReleaseControl:        "ReleaseControl",
		ReqClearAllError:         "ClearAllError",
		ReqDownloadMap:           "DownloadMap",
		ReqSoftEmergency:         "SoftEmergency",
		ReqStartSlam:             "StartSlam",
		ReqStopSlam:              "StopSlam",
		ReqMotorEnable:           "MotorEnable",
	}
	if name, ok := names[reqID]; ok {
		return name
	}
	return "Unknown"
}
