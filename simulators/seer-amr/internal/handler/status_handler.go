package handler

import (
	"encoding/json"
	"fmt"
	"math"
	"time"

	"virtual_amr/internal/lidar"
	"virtual_amr/internal/sim"
)

func (d *Dispatcher) handleInfo() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":       0,
		"create_on":      sim.CreateOnTimestamp(),
		"err_msg":        "",
		"id":             s.RobotID,
		"vehicle_id":     s.VehicleID,
		"model":          s.RobotModel,
		"version":        "v3.4.5-virtual",
		"dsp_version":    "v2.1.0-virtual",
		"current_ip":     s.CurrentIP,
		"MAC":            s.MAC,
		"current_map":    s.CurrentMap,
		"current_map_md5": s.CurrentMapMD5,
		"robot_note":     "Virtual AMR Simulator",
	}
}

func (d *Dispatcher) handleOperation() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":           0,
		"create_on":          sim.CreateOnTimestamp(),
		"err_msg":            "",
		"odo":                s.Odo,
		"today_odo":          s.TodayOdo,
		"time":               s.RunTimeMs,
		"total_time":         s.TotalTimeMs,
		"controller_temp":    s.ControllerTemp,
		"controller_humi":    s.ControllerHumi,
		"controller_voltage": s.ControllerVoltage,
	}
}

func (d *Dispatcher) handleLocation() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":        0,
		"create_on":       sim.CreateOnTimestamp(),
		"err_msg":         "",
		"robot_id":        s.RobotID,
		"x":               s.X,
		"y":               s.Y,
		"angle":           s.Angle,
		"confidence":      s.Confidence,
		"current_station": s.CurrentStation,
		"last_station":    s.LastStation,
		"loc_method":      s.LocMethod,
	}
}

func (d *Dispatcher) handleSpeed() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":       0,
		"create_on":      sim.CreateOnTimestamp(),
		"err_msg":        "",
		"is_stop":        s.IsStop,
		"vx":             s.Vx,
		"vy":             s.Vy,
		"w":              s.W,
		"steer":          s.Steer,
		"spin":           s.Spin,
		"r_vx":           s.RVx,
		"r_vy":           s.RVy,
		"r_w":            s.RW,
		"r_steer":        s.Steer,
		"r_spin":         s.Spin,
		"steer_angles":   []float64{0, 0},
		"r_steer_angles": []float64{0, 0},
	}
}

func (d *Dispatcher) handleBlock() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":     0,
		"create_on":    sim.CreateOnTimestamp(),
		"err_msg":      "",
		"blocked":      s.Blocked,
		"block_reason": s.BlockReason,
		"block_x":      s.BlockX,
		"block_y":      s.BlockY,
		"block_id":     s.BlockID,
		"slowed":       s.Slowed,
		"slow_reason":  s.SlowReason,
		"slow_x":       s.SlowX,
		"slow_y":       s.SlowY,
		"slow_id":      s.SlowID,
	}
}

func (d *Dispatcher) handleBattery() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":           0,
		"create_on":          sim.CreateOnTimestamp(),
		"err_msg":            "",
		"battery_level":      s.BatteryLevel,
		"battery_temp":       s.BatteryTemp,
		"charging":           s.Charging,
		"voltage":            s.Voltage,
		"current":            s.Current,
		"max_charge_voltage": s.MaxChargeVoltage,
		"max_charge_current": s.MaxChargeCurrent,
		"manual_charge":      s.ManualCharge,
		"auto_charge":        s.AutoCharge,
		"battery_cycle":      s.BatteryCycle,
		"battery_user_data":  "virtual_bms",
	}
}

func (d *Dispatcher) handleLaser(_ []byte) map[string]interface{} {
	scan := d.engine.ScanLidar()
	return map[string]interface{}{
		"ret_code":  0,
		"create_on": sim.CreateOnTimestamp(),
		"err_msg":   "",
		"lasers":    []lidar.LaserData{scan.LaserData},
	}
}

func (d *Dispatcher) handleArea() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":  0,
		"create_on": sim.CreateOnTimestamp(),
		"err_msg":   "",
		"area_ids":  s.AreaIDs,
	}
}

func (d *Dispatcher) handleEmergency() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":   0,
		"create_on":  sim.CreateOnTimestamp(),
		"err_msg":    "",
		"emergency":  s.Emergency,
		"driver_emc": s.DriverEmc,
		"electric":   s.Electric,
		"soft_emc":   s.SoftEmc,
	}
}

func (d *Dispatcher) handleIO() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code": 0,
		"di": []map[string]interface{}{
			{"id": 0, "source": "normal", "status": s.Emergency, "valid": true},
			{"id": 1, "source": "normal", "status": s.Blocked, "valid": true},
		},
		"do": []map[string]interface{}{
			{"id": 0, "source": "normal", "status": s.MotorLeft && s.MotorRight},
			{"id": 1, "source": "normal", "status": s.Charging},
		},
	}
}

func (d *Dispatcher) handleIMU() map[string]interface{} {
	s := d.engine.Snapshot()
	nowNsec := fmt.Sprintf("%d", time.Now().UnixNano())
	halfYaw := s.Angle * 0.5
	return map[string]interface{}{
		"ret_code":  0,
		"create_on": sim.CreateOnTimestamp(),
		"acc_x":     0.0,
		"acc_y":     0.0,
		"acc_z":     9.81,
		"pitch":     0.0,
		"roll":      0.0,
		"yaw":       s.Angle,
		"qw":        math.Round(math.Cos(halfYaw)*10000) / 10000,
		"qx":        0.0,
		"qy":        0.0,
		"qz":        math.Round(math.Sin(halfYaw)*10000) / 10000,
		"rot_off_x": 0,
		"rot_off_y": 0,
		"rot_off_z": 0,
		"rot_x":     0.0,
		"rot_y":     0.0,
		"rot_z":     s.W,
		"imu_header": map[string]string{
			"data_nsec": nowNsec,
			"pub_nsec":  nowNsec,
			"seq":       fmt.Sprintf("%d", time.Now().UnixMilli()%100000),
		},
	}
}

func (d *Dispatcher) handleRFID() map[string]interface{} {
	return map[string]interface{}{
		"ret_code":  0,
		"create_on": sim.CreateOnTimestamp(),
		"err_msg":   "",
		"rfids":     []int{},
	}
}

func (d *Dispatcher) handleUltrasonic() map[string]interface{} {
	s := d.engine.Snapshot()
	frontDist := 2.5
	if s.Blocked {
		frontDist = 0.45
	} else if s.Slowed {
		frontDist = 1.0
	}
	return map[string]interface{}{
		"ret_code":  0,
		"create_on": sim.CreateOnTimestamp(),
		"err_msg":   "",
		"ultrasonic_node": []map[string]interface{}{
			{"id": 0, "dist": frontDist, "valid": true},
			{"id": 1, "dist": frontDist, "valid": true},
		},
	}
}

func (d *Dispatcher) handlePGV() map[string]interface{} {
	return map[string]interface{}{
		"ret_code":  0,
		"create_on": sim.CreateOnTimestamp(),
		"err_msg":   "",
		"pgvs":      []interface{}{},
	}
}

func (d *Dispatcher) handleEncoder() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":      0,
		"encoder":       []int64{s.LeftEncoder, s.RightEncoder},
		"motor_encoder": []int64{s.LeftEncoder, s.RightEncoder},
	}
}

func (d *Dispatcher) handleNavigationStatus(body []byte) map[string]interface{} {
	var req struct {
		Simple bool `json:"simple"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	s := d.engine.Snapshot()
	resp := map[string]interface{}{
		"ret_code":         0,
		"create_on":        sim.CreateOnTimestamp(),
		"err_msg":          "",
		"task_status":      s.TaskStatus,
		"task_type":        s.TaskType,
		"target_id":        s.TargetID,
		"move_status_info": s.MoveStatusInfo,
	}
	if !req.Simple {
		resp["target_point"] = s.TargetPoint
		resp["finished_path"] = s.FinishedPath
		resp["unfinished_path"] = s.UnfinishedPath
		resp["containers"] = []interface{}{}
	}
	return resp
}

func (d *Dispatcher) handleLocalization() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":     0,
		"create_on":    sim.CreateOnTimestamp(),
		"err_msg":      "",
		"reloc_status": s.RelocStatus,
	}
}

func (d *Dispatcher) handleMapStatus() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":       0,
		"create_on":      sim.CreateOnTimestamp(),
		"err_msg":        "",
		"loadmap_status": s.LoadmapStatus,
	}
}

func (d *Dispatcher) handleScanningStatus(body []byte) map[string]interface{} {
	var req struct {
		ReturnResultMap bool `json:"return_resultmap"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	s := d.engine.Snapshot()
	resp := map[string]interface{}{
		"ret_code":    0,
		"create_on":   sim.CreateOnTimestamp(),
		"err_msg":     "",
		"slam_status": s.SlamStatus,
	}
	if req.ReturnResultMap {
		if md := d.engine.MapStore().Active(); md != nil {
			resp["resultmap"] = string(md.RawJSON)
		}
	}
	return resp
}

func (d *Dispatcher) handleAlarmStatus() map[string]interface{} {
	s := d.engine.Snapshot()
	return map[string]interface{}{
		"ret_code":  0,
		"create_on": sim.CreateOnTimestamp(),
		"err_msg":   "",
		"fatals":    s.Fatals,
		"errors":    s.Errors,
		"warnings":  s.Warnings,
		"notices":   s.Notices,
	}
}

func (d *Dispatcher) handleStatusAll1(body []byte) map[string]interface{} {
	var req struct {
		ReturnLaser   bool `json:"return_laser"`
		ReturnBeams3D bool `json:"return_beams3D"`
		ReturnMid360  bool `json:"return_mid360"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}

	s := d.engine.Snapshot()
	var lasers []lidar.LaserData
	if req.ReturnLaser {
		scan := d.engine.ScanLidar()
		lasers = []lidar.LaserData{scan.LaserData}
	} else {
		lasers = []lidar.LaserData{}
	}

	return map[string]interface{}{
		"ret_code":           0,
		"create_on":          sim.CreateOnTimestamp(),
		"err_msg":            "",
		"odo":                s.Odo,
		"today_odo":          s.TodayOdo,
		"time":               s.RunTimeMs,
		"total_time":         s.TotalTimeMs,
		"controller_temp":    s.ControllerTemp,
		"controller_humi":    s.ControllerHumi,
		"controller_voltage": s.ControllerVoltage,
		"x":                  s.X,
		"y":                  s.Y,
		"angle":              s.Angle,
		"confidence":         s.Confidence,
		"current_station":    s.CurrentStation,
		"last_station":       s.LastStation,
		"vx":                 s.Vx,
		"vy":                 s.Vy,
		"w":                  s.W,
		"steer":              s.Steer,
		"spin":               s.Spin,
		"r_vx":               s.RVx,
		"r_vy":               s.RVy,
		"r_w":                s.RW,
		"r_steer":            s.Steer,
		"r_spin":             s.Spin,
		"steer_angles":       []float64{0, 0},
		"r_steer_angles":     []float64{0, 0},
		"is_stop":            s.IsStop,
		"blocked":            s.Blocked,
		"block_reason":       s.BlockReason,
		"block_x":            s.BlockX,
		"block_y":            s.BlockY,
		"block_id":           s.BlockID,
		"slowed":             s.Slowed,
		"slow_reason":        s.SlowReason,
		"slow_x":             s.SlowX,
		"slow_y":             s.SlowY,
		"slow_id":            s.SlowID,
		"battery_level":      s.BatteryLevel,
		"battery_temp":       s.BatteryTemp,
		"charging":           s.Charging,
		"voltage":            s.Voltage,
		"current":            s.Current,
		"max_charge_voltage": s.MaxChargeVoltage,
		"max_charge_current": s.MaxChargeCurrent,
		"manual_charge":      s.ManualCharge,
		"auto_charge":        s.AutoCharge,
		"battery_cycle":      s.BatteryCycle,
		"lasers":             lasers,
		"path":               s.PathCoords,
		"area_ids":           s.AreaIDs,
		"emergency":          s.Emergency || s.SoftEmc,
		"driver_emc":         s.DriverEmc,
		"DI": []map[string]interface{}{
			{"id": 0, "source": "normal", "status": s.Emergency, "valid": true},
		},
		"DO": []map[string]interface{}{
			{"id": 0, "source": "normal", "status": s.MotorLeft && s.MotorRight},
		},
		"yaw":                s.Angle,
		"roll":               0.0,
		"pitch":              0.0,
		"ultrasonic_nodes":   []interface{}{},
		"pgvs":               []interface{}{},
		"task_status":        s.TaskStatus,
		"task_type":          s.TaskType,
		"target_id":          s.TargetID,
		"target_point":       s.TargetPoint,
		"finished_path":      s.FinishedPath,
		"unfinished_path":    s.UnfinishedPath,
		"reloc_status":       s.RelocStatus,
		"loadmap_status":     s.LoadmapStatus,
		"slam_status":        s.SlamStatus,
		"jack_mode":          true,
		"jack_enable":        true,
		"jack_isFull":        s.JackIsFull,
		"jack_height":        s.JackHeight,
		"roller_isFull":      false,
		"fatals":             s.Fatals,
		"errors":             s.Errors,
		"warnings":           s.Warnings,
		"notices":            s.Notices,
		"fatals_solution":    []interface{}{},
		"errors_solution":    []interface{}{},
		"warnings_solution":  []interface{}{},
		"notices_solution":   []interface{}{},
		"current_map":        s.CurrentMap,
		"current_map_md5":    s.CurrentMapMD5,
		"ssid":               "VirtualAMR-WiFi",
		"rssi":               -45.0,
		"current_ip":         s.CurrentIP,
		"MAC":                s.MAC,
		"rfids":              []int{},
		"battery_user_data":  "virtual_bms",
		"vehicle_id":         s.VehicleID,
		"robot_note":         "Virtual AMR Simulator",
		"move_status_info":   s.MoveStatusInfo,
		"containers":         []interface{}{},
		"current_lock":       s.CurrentLock,
		"loc_method":         s.LocMethod,
	}
}

func (d *Dispatcher) handleStatusAll2(body []byte) map[string]interface{} {
	var req struct {
		ReturnLaser bool `json:"return_laser"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	s := d.engine.Snapshot()
	var lasers []lidar.LaserData
	if req.ReturnLaser {
		scan := d.engine.ScanLidar()
		lasers = []lidar.LaserData{scan.LaserData}
	} else {
		lasers = []lidar.LaserData{}
	}

	return map[string]interface{}{
		"ret_code":         0,
		"create_on":        sim.CreateOnTimestamp(),
		"err_msg":          "",
		"mode":             1,
		"x":                s.X,
		"y":                s.Y,
		"angle":            s.Angle,
		"confidence":       s.Confidence,
		"current_station":  s.CurrentStation,
		"last_station":     s.LastStation,
		"vx":               s.Vx,
		"vy":               s.Vy,
		"w":                s.W,
		"steer":            s.Steer,
		"spin":             s.Spin,
		"r_vx":             s.RVx,
		"r_vy":             s.RVy,
		"r_w":              s.RW,
		"r_steer":          s.Steer,
		"r_spin":           s.Spin,
		"steer_angles":     []float64{0, 0},
		"r_steer_angles":   []float64{0, 0},
		"is_stop":          s.IsStop,
		"blocked":          s.Blocked,
		"block_reason":     s.BlockReason,
		"block_x":          s.BlockX,
		"block_y":          s.BlockY,
		"slowed":           s.Slowed,
		"slow_reason":      s.SlowReason,
		"slow_x":           s.SlowX,
		"slow_y":           s.SlowY,
		"lasers":           lasers,
		"path":             s.PathCoords,
		"area_ids":         s.AreaIDs,
		"emergency":        s.Emergency || s.SoftEmc,
		"driver_emc":       s.DriverEmc,
		"DI":               []interface{}{},
		"DO":               []interface{}{},
		"yaw":              s.Angle,
		"roll":             0.0,
		"pitch":            0.0,
		"ultrasonic_nodes": []interface{}{},
		"pgvs":             []interface{}{},
		"task_status":      s.TaskStatus,
		"task_type":        s.TaskType,
		"target_id":        s.TargetID,
		"target_point":     s.TargetPoint,
		"finished_path":    s.FinishedPath,
		"unfinished_path":  s.UnfinishedPath,
		"fatals":           s.Fatals,
		"errors":           s.Errors,
		"warnings":         s.Warnings,
		"notices":          s.Notices,
	}
}

func (d *Dispatcher) handleTaskStatus(body []byte) map[string]interface{} {
	var req struct {
		TaskIDs []string `json:"task_ids"`
	}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &req)
	}
	s := d.engine.Snapshot()

	items := make([]map[string]interface{}, 0, len(s.TaskLegs))
	if len(req.TaskIDs) > 0 {
		byID := make(map[string]sim.TaskLegState, len(s.TaskLegs))
		for _, leg := range s.TaskLegs {
			byID[leg.TaskID] = leg
		}
		for _, id := range req.TaskIDs {
			if leg, ok := byID[id]; ok {
				items = append(items, map[string]interface{}{
					"task_id": leg.TaskID,
					"status":  leg.Status,
					"type":    leg.Type,
				})
			} else {
				items = append(items, map[string]interface{}{
					"task_id": id,
					"status":  404,
					"type":    0,
				})
			}
		}
	} else {
		for _, leg := range s.TaskLegs {
			items = append(items, map[string]interface{}{
				"task_id": leg.TaskID,
				"status":  leg.Status,
				"type":    leg.Type,
			})
		}
	}

	return map[string]interface{}{
		"ret_code": 0,
		"err_msg":  "",
		"task_status_package": map[string]interface{}{
			"closest_target":   s.ClosestTarget,
			"source_name":      s.SourceName,
			"target_name":      s.TargetID,
			"percentage":       s.TaskPercentage,
			"distance":         s.RemainDistance,
			"task_status_list": items,
			"info":             s.MoveStatusInfo,
		},
	}
}

func (d *Dispatcher) handleRobotStatusMap() map[string]interface{} {
	s := d.engine.Snapshot()
	names, metas := d.engine.MapStore().ListMaps()
	return map[string]interface{}{
		"ret_code":        0,
		"create_on":       sim.CreateOnTimestamp(),
		"err_msg":         "",
		"current_map":     s.CurrentMap,
		"current_map_md5": s.CurrentMapMD5,
		"maps":            names,
		"map_files_info":  metas,
	}
}

func (d *Dispatcher) handleStationInfo() map[string]interface{} {
	md := d.engine.MapStore().Active()
	stations := make([]map[string]interface{}, 0)
	if md != nil {
		stations = make([]map[string]interface{}, 0, len(md.Stations))
		for _, st := range md.Stations {
			stations = append(stations, map[string]interface{}{
				"id":   st.ID,
				"type": st.Type,
				"x":    st.X,
				"y":    st.Y,
				"r":    st.Dir,
				"desc": st.Desc,
			})
		}
	}
	return map[string]interface{}{
		"ret_code":  0,
		"create_on": sim.CreateOnTimestamp(),
		"err_msg":   "",
		"stations":  stations,
	}
}
