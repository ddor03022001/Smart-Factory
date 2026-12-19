package handler

import (
	"encoding/json"
	"fmt"

	"virtual_amr/internal/sim"
)

func (d *Dispatcher) handlePauseNavigation() baseResponse {
	if err := d.engine.PauseNavigation(); err != nil {
		return simpleResp(40010, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handleResumeNavigate() baseResponse {
	if err := d.engine.ResumeNavigation(); err != nil {
		return simpleResp(40010, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handleCancelNavigate() baseResponse {
	if err := d.engine.CancelNavigation(); err != nil {
		return simpleResp(40010, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handlePureFixedPath(body []byte) baseResponse {
	var req struct {
		SourceID string `json:"source_id"`
		ID       string `json:"id"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return simpleResp(40001, fmt.Sprintf("invalid pure_fixed_path json: %v", err))
	}
	if req.ID == "" {
		return simpleResp(40001, "target id is required")
	}
	if err := d.engine.StartPureFixedPath(req.SourceID, req.ID); err != nil {
		return simpleResp(40011, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handleGetNavigatePath(body []byte) map[string]interface{} {
	var req struct {
		ID             string `json:"id"`
		ReturnStations string `json:"return_stations"`
	}
	if err := json.Unmarshal(body, &req); err != nil || req.ID == "" {
		return map[string]interface{}{
			"ret_code":  40001,
			"create_on": sim.CreateOnTimestamp(),
			"err_msg":   "invalid get_navigate_path request",
			"path":      []string{},
		}
	}
	stations, err := d.engine.PlanNavigatePath(req.ID)
	if err != nil {
		return map[string]interface{}{
			"ret_code":  40012,
			"create_on": sim.CreateOnTimestamp(),
			"err_msg":   err.Error(),
			"path":      []string{},
		}
	}
	return map[string]interface{}{
		"ret_code":  0,
		"create_on": sim.CreateOnTimestamp(),
		"err_msg":   "",
		"path":      stations,
	}
}

func (d *Dispatcher) handleFixedDistance(body []byte) baseResponse {
	var req struct {
		Dist float64 `json:"dist"`
		Vx   float64 `json:"vx"`
		Vy   float64 `json:"vy"`
		Mode int     `json:"mode"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return simpleResp(40001, fmt.Sprintf("invalid fixed_distance json: %v", err))
	}
	if err := d.engine.StartFixedDistance(req.Dist, req.Vx, req.Vy); err != nil {
		return simpleResp(40013, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handleRotation(body []byte) baseResponse {
	var req struct {
		Angle float64 `json:"angle"`
		Vw    float64 `json:"vw"`
		Mode  int     `json:"mode"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return simpleResp(40001, fmt.Sprintf("invalid rotation json: %v", err))
	}
	if err := d.engine.StartRotation(req.Angle, req.Vw); err != nil {
		return simpleResp(40014, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handleCircularMotion(body []byte) baseResponse {
	var req struct {
		RotRadius int     `json:"rot_radius"`
		RotDegree int     `json:"rot_degree"`
		RotSpeed  float64 `json:"rot_speed"`
		Mode      int     `json:"mode"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return simpleResp(40001, fmt.Sprintf("invalid circular_motion json: %v", err))
	}
	if err := d.engine.StartCircularMotion(req.RotRadius, req.RotDegree, req.RotSpeed); err != nil {
		return simpleResp(40015, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handleDesignatedNavigation(body []byte) baseResponse {
	var req struct {
		MoveTaskList []sim.DesignatedTaskInput `json:"move_task_list"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return simpleResp(40001, fmt.Sprintf("invalid designated_navigation json: %v", err))
	}
	if err := d.engine.StartDesignatedNavigation(req.MoveTaskList); err != nil {
		return simpleResp(40016, err.Error())
	}
	return okResp()
}
