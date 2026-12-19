package handler

import (
	"encoding/json"
	"fmt"
)

func (d *Dispatcher) handleStopRobot() baseResponse {
	d.engine.StopRobot()
	return okResp()
}

func (d *Dispatcher) handleRelocation(body []byte) baseResponse {
	var req struct {
		IsAuto bool    `json:"isAuto"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Angle  float64 `json:"angle"`
		Length float64 `json:"length"`
		Home   bool    `json:"home"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return simpleResp(40001, fmt.Sprintf("invalid relocation json: %v", err))
		}
	}
	if err := d.engine.StartRelocation(req.IsAuto, req.X, req.Y, req.Angle, req.Home); err != nil {
		return simpleResp(40002, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handleCancelRelocation() baseResponse {
	d.engine.CancelRelocation()
	return okResp()
}

func (d *Dispatcher) handleOpenLoopMotion(body []byte) baseResponse {
	var req struct {
		VX        float64 `json:"vx"`
		VY        float64 `json:"vy"`
		W         float64 `json:"w"`
		Steer     float64 `json:"steer"`
		RealSteer float64 `json:"real_steer"`
		Duration  float64 `json:"duration"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return simpleResp(40001, fmt.Sprintf("invalid open loop json: %v", err))
		}
	}
	if err := d.engine.StartOpenLoopMotion(req.VX, req.VY, req.W, req.Steer, req.RealSteer, req.Duration); err != nil {
		return simpleResp(40003, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handleSwitchMap(body []byte) baseResponse {
	var req struct {
		MapName string `json:"map_name"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return simpleResp(40001, fmt.Sprintf("invalid switch_map json: %v", err))
		}
	}
	if req.MapName == "" {
		return simpleResp(40001, "map_name is required")
	}
	if err := d.engine.SwitchMap(req.MapName); err != nil {
		return simpleResp(40004, err.Error())
	}
	return okResp()
}

func (d *Dispatcher) handleLoadMap(body []byte) baseResponse {
	if len(body) == 0 {
		return simpleResp(40001, "empty map payload")
	}
	if err := d.engine.LoadMapRaw(body); err != nil {
		return simpleResp(40005, err.Error())
	}
	return okResp()
}
