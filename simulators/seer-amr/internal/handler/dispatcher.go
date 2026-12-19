package handler

import (
	"encoding/json"
	"fmt"

	"virtual_amr/internal/protocol"
	"virtual_amr/internal/sim"
)

// Dispatcher routes incoming SEER TCP frames to the matching handler based on ReqID and PortRole.
type Dispatcher struct {
	engine *sim.Engine
}

// NewDispatcher creates a SEER command dispatcher backed by the simulation engine.
func NewDispatcher(engine *sim.Engine) *Dispatcher {
	return &Dispatcher{engine: engine}
}

// Handle implements protocol.HandlerFunc.
func (d *Dispatcher) Handle(req *protocol.RequestContext) (uint16, []byte, error) {
	resID := protocol.ResponseID(req.ReqID)

	// Disambiguate Cmd 2022: Control port = SwitchMap, Config port = GetMap
	if req.ReqID == protocol.ReqSwitchMap && req.Role == protocol.PortConfig {
		return d.jsonOK(resID, d.handleGetMap())
	}

	switch req.ReqID {
	// Status (19204)
	case protocol.ReqInfo:
		return d.jsonOK(resID, d.handleInfo())
	case protocol.ReqOperation:
		return d.jsonOK(resID, d.handleOperation())
	case protocol.ReqLocation:
		return d.jsonOK(resID, d.handleLocation())
	case protocol.ReqSpeed:
		return d.jsonOK(resID, d.handleSpeed())
	case protocol.ReqBlock:
		return d.jsonOK(resID, d.handleBlock())
	case protocol.ReqBattery:
		return d.jsonOK(resID, d.handleBattery())
	case protocol.ReqLaser:
		return d.jsonOK(resID, d.handleLaser(req.Body))
	case protocol.ReqArea:
		return d.jsonOK(resID, d.handleArea())
	case protocol.ReqEmergency:
		return d.jsonOK(resID, d.handleEmergency())
	case protocol.ReqIO:
		return d.jsonOK(resID, d.handleIO())
	case protocol.ReqIMU:
		return d.jsonOK(resID, d.handleIMU())
	case protocol.ReqRFID:
		return d.jsonOK(resID, d.handleRFID())
	case protocol.ReqUltrasonic:
		return d.jsonOK(resID, d.handleUltrasonic())
	case protocol.ReqPGV:
		return d.jsonOK(resID, d.handlePGV())
	case protocol.ReqEncoder:
		return d.jsonOK(resID, d.handleEncoder())
	case protocol.ReqNavigationStatus:
		return d.jsonOK(resID, d.handleNavigationStatus(req.Body))
	case protocol.ReqLocalization:
		return d.jsonOK(resID, d.handleLocalization())
	case protocol.ReqMapStatus:
		return d.jsonOK(resID, d.handleMapStatus())
	case protocol.ReqScanningStatus:
		return d.jsonOK(resID, d.handleScanningStatus(req.Body))
	case protocol.ReqQueryRobotAlarmStatus:
		return d.jsonOK(resID, d.handleAlarmStatus())
	case protocol.ReqRobotStatusAll1:
		return d.jsonOK(resID, d.handleStatusAll1(req.Body))
	case protocol.ReqRobotStatusAll2:
		return d.jsonOK(resID, d.handleStatusAll2(req.Body))
	case protocol.ReqTaskStatus:
		return d.jsonOK(resID, d.handleTaskStatus(req.Body))
	case protocol.ReqRobotStatusMap:
		return d.jsonOK(resID, d.handleRobotStatusMap())
	case protocol.ReqStationInfoCurrentMap:
		return d.jsonOK(resID, d.handleStationInfo())

	// Control (19205)
	case protocol.ReqStopRobot:
		return d.jsonOK(resID, d.handleStopRobot())
	case protocol.ReqRelocation:
		return d.jsonOK(resID, d.handleRelocation(req.Body))
	case protocol.ReqCancelReloc:
		return d.jsonOK(resID, d.handleCancelRelocation())
	case protocol.ReqOpenLoopMotion:
		return d.jsonOK(resID, d.handleOpenLoopMotion(req.Body))
	case protocol.ReqSwitchMap:
		return d.jsonOK(resID, d.handleSwitchMap(req.Body))
	case protocol.ReqLoadMap:
		return d.jsonOK(resID, d.handleLoadMap(req.Body))

	// Navigation (19206)
	case protocol.ReqPauseNavigation:
		return d.jsonOK(resID, d.handlePauseNavigation())
	case protocol.ReqResumeNavigate:
		return d.jsonOK(resID, d.handleResumeNavigate())
	case protocol.ReqCancelNavigate:
		return d.jsonOK(resID, d.handleCancelNavigate())
	case protocol.ReqPureFixedPath:
		return d.jsonOK(resID, d.handlePureFixedPath(req.Body))
	case protocol.ReqGetNavigatePath:
		return d.jsonOK(resID, d.handleGetNavigatePath(req.Body))
	case protocol.ReqFixedDistance:
		return d.jsonOK(resID, d.handleFixedDistance(req.Body))
	case protocol.ReqRotation:
		return d.jsonOK(resID, d.handleRotation(req.Body))
	case protocol.ReqCircularMotion:
		return d.jsonOK(resID, d.handleCircularMotion(req.Body))
	case protocol.ReqDesignatedNavigation:
		return d.jsonOK(resID, d.handleDesignatedNavigation(req.Body))

	// Config (19207)
	case protocol.ReqPreemptControl:
		return d.jsonOK(resID, d.handlePreemptControl(req.Body, req.RemoteIP))
	case protocol.ReqReleaseControl:
		return d.jsonOK(resID, d.handleReleaseControl())
	case protocol.ReqClearAllError:
		return d.jsonOK(resID, d.handleClearAllError(req.Body))
	case protocol.ReqDownloadMap:
		return d.handleDownloadMap(resID, req.Body)

	// Other / Push (19210)
	case protocol.ReqSoftEmergency:
		return d.jsonOK(resID, d.handleSoftEmergency(req.Body))
	case protocol.ReqStartSlam:
		return d.jsonOK(resID, d.handleStartSlam(req.Body, req.RemoteIP))
	case protocol.ReqStopSlam:
		return d.jsonOK(resID, d.handleStopSlam())
	case protocol.ReqMotorEnable:
		return d.jsonOK(resID, d.handleMotorEnable(req.Body))

	default:
		return d.jsonOK(resID, simpleResp(40000, fmt.Sprintf("unsupported command req_id=%d", req.ReqID)))
	}
}

func (d *Dispatcher) jsonOK(resID uint16, payload interface{}) (uint16, []byte, error) {
	b, err := json.Marshal(payload)
	if err != nil {
		return resID, nil, err
	}
	return resID, b, nil
}

type baseResponse struct {
	RetCode  int    `json:"ret_code"`
	CreateOn string `json:"create_on"`
	ErrMsg   string `json:"err_msg"`
}

func okResp() baseResponse {
	return baseResponse{
		RetCode:  0,
		CreateOn: sim.CreateOnTimestamp(),
		ErrMsg:   "",
	}
}

func simpleResp(code int, errMsg string) baseResponse {
	return baseResponse{
		RetCode:  code,
		CreateOn: sim.CreateOnTimestamp(),
		ErrMsg:   errMsg,
	}
}
