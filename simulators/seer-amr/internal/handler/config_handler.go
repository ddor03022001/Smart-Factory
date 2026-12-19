package handler

import (
	"encoding/json"
	"fmt"

	"virtual_amr/internal/sim"
)

func (d *Dispatcher) handleGetMap() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":        0,
		"create_on":       sim.CreateOnTimestamp(),
		"err_msg":         "",
		"loadmap_status":  s.LoadmapStatus,
		"current_map":     s.CurrentMap,
		"current_map_md5": s.CurrentMapMD5,
	}
}

func (d *Dispatcher) handlePreemptControl(body []byte, remoteIP string) baseResponse {
	var req struct {
		NickName string `json:"nick_name"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	d.engine.PreemptControl(req.NickName, remoteIP)
	return okResp()
}

func (d *Dispatcher) handleReleaseControl() baseResponse {
	d.engine.ReleaseControl()
	return okResp()
}

func (d *Dispatcher) handleClearAllError(body []byte) baseResponse {
	var req struct {
		ErrorCodes []int `json:"error_codes"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	d.engine.ClearRobotErrors(req.ErrorCodes)
	return okResp()
}

func (d *Dispatcher) handleDownloadMap(resID uint16, body []byte) (uint16, []byte, error) {
	var req struct {
		MapName string `json:"map_name"`
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			return d.jsonOK(resID, simpleResp(40001, fmt.Sprintf("invalid download_map json: %v", err)))
		}
	}
	mapName := req.MapName
	if mapName == "" {
		if md := d.engine.MapStore().Active(); md != nil {
			mapName = md.Name
		}
	}
	raw, err := d.engine.MapStore().ReadRawMap(mapName)
	if err != nil {
		return d.jsonOK(resID, simpleResp(40004, err.Error()))
	}
	return resID, raw, nil
}
