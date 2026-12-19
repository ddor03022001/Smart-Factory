package handler

import (
	"encoding/json"
	"fmt"
)

func (d *Dispatcher) handleSoftEmergency(body []byte) baseResponse {
	var req struct {
		Status bool `json:"status"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return simpleResp(40001, fmt.Sprintf("invalid soft_emergency json: %v", err))
		}
	}
	d.engine.SetSoftEmergency(req.Status)
	return okResp()
}

func (d *Dispatcher) handleStartSlam(body []byte, remoteIP string) baseResponse {
	var req struct {
		SlamType int  `json:"slam_type"`
		RealTime bool `json:"real_time"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return simpleResp(40001, fmt.Sprintf("invalid start_slam json: %v", err))
		}
	}
	d.engine.StartSlam(req.SlamType, req.RealTime, remoteIP)
	return okResp()
}

func (d *Dispatcher) handleStopSlam() baseResponse {
	d.engine.StopSlam()
	return okResp()
}

func (d *Dispatcher) handleMotorEnable(body []byte) baseResponse {
	var req struct {
		MotorName string `json:"motor_name"`
		Enable    bool   `json:"enable"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return simpleResp(40001, fmt.Sprintf("invalid motor_enable json: %v", err))
		}
	}
	if err := d.engine.SetMotorEnable(req.MotorName, req.Enable); err != nil {
		return simpleResp(40020, err.Error())
	}
	return okResp()
}
