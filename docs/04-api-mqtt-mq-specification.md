# 04. Đặc Tả API RESTful, Cấu Trúc MQTT Topic & Message Queue

Tài liệu này quy chuẩn hóa toàn bộ giao thức giao tiếp cho hệ thống mới, được thiết kế dựa trên thực tế vận hành đã khảo sát từ hệ thống Megvii Hà Đồ (`tes-http_api.yaml`, `tes-conf.yaml` `routingRule`, `hub-connecter-conf.yaml`, `plugin-conf.yaml`, `router-default-http.conf`, `web-eoms-env.json`, `web-tesplay-env.json` và payload thực tế trong log `tes/info.log`), đồng thời chuẩn hóa theo thông lệ RESTful hiện đại và tương thích **VDA 5050 v2.x**.

---

## 1. Đặc Tả API RESTful (External & Internal)

### 1.1. Quy Ước Chung (Headers, Envelope, Idempotency & Mã Lỗi)

Mọi lời gọi đi qua `api-gateway` (`https://{host}/api/v1/...`) bắt buộc tuân theo chuẩn sau:

- **HTTP Headers bắt buộc:**
  - `Authorization: Bearer <JWT>` (cho Web/PDA) hoặc `X-API-Key: <key>` + `X-Signature: HMAC-SHA256(...)` (cho WMS/WES/ERP).
  - `X-Request-Id: <uuid-v7>` — Khóa chống trùng lặp (**Idempotency Key** cho mọi request ghi `POST`/`PUT`/`DELETE`, lưu cache 24 giờ trên Redis + `UNIQUE(client_code, request_id)` trên DB).
  - `Trace-Id: <w3c-traceparent>` — Tự động sinh tại `api-gateway` nếu client không gửi (kế thừa cơ chế `$uuid` trong `router-default-http.conf`).
  - `X-Client-Code: WMS | WES | EOMS | PLUGIN` — Xác định nguồn gọi để phân tách quyền khóa (`who_lock`).
- **Response Envelope chuẩn:**
  ```json
  {
    "code": 0,
    "errorCode": "OK",
    "message": "success",
    "traceId": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
    "timestamp": "2026-12-08T02:35:00.123Z",
    "data": {}
  }
  ```
- **Quy ước nhóm mã lỗi (`errorCode`):**
  - `0` / `OK`: Thành công.
  - `400xx`: Lỗi đầu vào, thiếu trường, trùng `request_id` với payload khác (`40009: IDEMPOTENCY_CONFLICT`).
  - `404xx`: Không tìm thấy `region`, `node`, `device`, `container`, `task`.
  - `409xx`: Xung đột tài nguyên (`40901: CONTAINER_LOCKED`, `40902: STATION_OCCUPIED`, `40903: SEGMENT_LOCKED`, `40904: SAFE_AREA_ACTIVE`).
  - `42900`: Vượt ngưỡng Rate Limit theo cấu hình bảng/policy gateway.
  - `503xx`: Không có xe khả dụng (`50301: NO_ELIGIBLE_DEVICE`), đường bị chặn hoàn toàn (`50302: NO_PATH_AVAILABLE`), PLC/Gateway mất kết nối (`50303: DEVICE_UNREACHABLE`).

---

### 1.2. Nhóm API Tích Hợp WMS / WES & Điều Phối Nhiệm Vụ (`order-task-orchestrator`)

| Method | Endpoint | Ánh Xạ Từ Hà Đồ Cũ | Mô Tả Chức Năng |
| :--- | :--- | :--- | :--- |
| `POST` | `/api/v1/tasks` | `/tes/apiv2/newMovePodTask` | Tạo nhiệm vụ mới (vận chuyển container, di chuyển xe, sạc, đổi tầng, khóa vùng). Hỗ trợ idempotency theo `X-Request-Id`. |
| `POST` | `/api/v1/tasks/batch` | *(mới)* | Tạo lô nhiệm vụ kèm danh sách phụ thuộc (`dependencies`) trong 1 giao dịch nguyên tử. |
| `GET` | `/api/v1/tasks/{taskId}` | `/tes/apiv2/queryTask` | Tra cứu chi tiết Task, danh sách Step DAG, xe đang gán, ETA và trạng thái bàn giao trạm. |
| `POST` | `/api/v1/tasks/{taskId}/cancel` | `/tes/apiv2/cancelTask` | Hủy nhiệm vụ an toàn (nếu xe đã nâng hàng, hỗ trợ chính sách `RETURN_TO_SRC` hoặc `DROP_NEAREST`). |
| `PATCH` | `/api/v1/tasks/{taskId}/priority` | *(nâng cấp)* | Điều chỉnh độ ưu tiên động (`0..100`) kích hoạt tái lập lịch ở chu kỳ Global Dispatch kế tiếp. |
| `POST` | `/api/v1/containers/register` | `/tes/apiv2/multiAddPod` | Đăng ký mới hoặc cập nhật vị trí container/pallet/kệ tại 1 node hoặc storage slot. |
| `DELETE` | `/api/v1/containers/{containerId}` | *(chuẩn hóa)* | Gỡ bỏ container khỏi kho (chỉ cho phép khi `lock_status = FREE`). |
| `POST` | `/api/v1/stations/{stationCode}/interactive` | `/tes/apiv2/setStationInteractiveStatus` | Cập nhật trạng thái bắt tay trạm làm việc (`READY_LOAD`, `READY_UNLOAD`, `LOAD_DONE`, `UNLOAD_DONE`). |
| `POST` | `/api/v1/stations/{stationCode}/occupy` | `/tes/apiv2/occupyStation` | Khóa/chiếm dụng trạm hoặc giải phóng (`DELETE .../occupy` thay cho `/releaseStation`). |
| `PUT` | `/api/v1/webhooks/subscriptions` | `/tes/apiv2/config/setMessageCallback` | Đăng ký URL nhận sự kiện Webhook theo nhóm sự kiện (`TASK_STATUS`, `STEP_DONE`, `POD_MOVED`, `DEVICE_ALARM`, `PLC_SIGNAL`). |

**Ví dụ Request — Tạo nhiệm vụ vận chuyển Pallet liên tầng (`POST /api/v1/tasks`):**
```json
{
  "warehouseId": "WH_VN_01",
  "regionId": "REG_PS_01",
  "bizOrderId": "WMS-OUT-20261208-00088",
  "bizType": "OUTBOUND",
  "taskType": "MOVE_POD",
  "priority": 80,
  "containerId": "PALLET_009421",
  "source": {
    "type": "CONTAINER_CURRENT",
    "fallbackNodeCode": "F3_R04_C12"
  },
  "destination": {
    "type": "STATION",
    "refCode": "ST_OUT_L1_02",
    "unloadPod": true,
    "podFaceDeg": 90.0
  },
  "constraints": {
    "targetGroupId": "GRP_SHUTTLE_A",
    "carryMode": "POD_TRANSFER",
    "turnPolicy": "ASYNC"
  },
  "dependsOnTaskIds": [],
  "callbackUrl": "https://wms.internal/api/rcs/callback"
}
```

**Ví dụ Webhook Callback (từ `outbox_events` đẩy về WMS, đảm bảo At-Least-Once với chữ ký HMAC):**
```json
{
  "eventId": "726491827364918273",
  "eventType": "TASK_STATUS_CHANGED",
  "occurredAt": "2026-12-08T02:38:12.450Z",
  "taskId": "726491000012345678",
  "bizOrderId": "WMS-OUT-20261208-00088",
  "status": "SUCCEEDED",
  "containerId": "PALLET_009421",
  "currentNodeCode": "ST_OUT_L1_02",
  "assignedDeviceId": "PS_014",
  "metrics": {
    "allocDurationMs": 1240,
    "execDurationMs": 48320,
    "crossFloorCount": 1
  }
}
```
*Quy tắc Retry Outbox:* Exponential backoff `2s → 5s → 15s → 30s → 60s` (tối đa 10 lần); nếu vẫn lỗi HTTP != 2xx thì chuyển trạng thái `DEAD_LETTER` và phát cảnh báo vận hành.

---

### 1.3. Nhóm API Quản Lý Bản Đồ, Đội Xe, Giao Thông & Giám Sát 2D

| Method | Endpoint | Service Đích | Mô Tả |
| :--- | :--- | :--- | :--- |
| `GET` | `/api/v1/regions` | `map-topology-service` | Lấy danh sách khu vực, phiên bản bản đồ đang hiệu lực, danh sách `subMaps` và tổng quan sức chứa (thay `/apiv2/getRegionList`). |
| `POST` | `/api/v1/regions/{regionId}/maps/publish` | `map-topology-service` | Xuất bản phiên bản bản đồ mới (atomic validation đồ thị, phát event `map.version.published` cho Traffic Engine & OTA cho robot). |
| `PATCH` | `/api/v1/maps/{mapId}/nodes/{nodeCode}/status` | `map-topology-service` | Mở / Cấm xe có tải / Cấm tuyệt đối 1 nút (`OPEN`, `NO_LOADED_PASS`, `BLOCKED`) có hiệu lực tức thì trên Traffic Engine. |
| `GET` | `/api/v1/devices` | `fleet-dispatch-service` | Danh sách thiết bị theo `regionId`, `deviceClass`, `onlineStatus`, `dispatchState`. |
| `POST` | `/api/v1/devices/{deviceId}/control` | `fleet-dispatch-service` | Thao tác vận hành: `PAUSE`, `RESUME`, `ENABLE`, `DISABLE`, `FORCE_HOMING`, `FORCE_CHARGE`, `SET_MODE` (`RESCUE`/`LEARN`), `EXTRACT_LOG`. |
| `POST` | `/api/v1/traffic/segments/{segmentCode}/lock` | `traffic-routing-engine` | Khóa/mở khóa đoạn giao thông từ hệ thống ngoài hoặc vận hành viên (`DELETE .../lock` để mở khóa). |
| `POST` | `/api/v1/safety/areas/{areaCode}/lock` | `traffic-routing-engine` | Kích hoạt dừng an toàn toàn bộ AGV/Shuttle/Thang nâng trong Safe Area (hoặc giải phóng khi cửa đóng an toàn). |
| `GET` | `/api/v1/traffic/deadlocks` | `traffic-routing-engine` | Xem các vòng lặp kẹt xe đang hoạt động và can thiệp thủ công nếu giải tự động thất bại. |
| `POST` | `/api/v1/monitor/focus` | `telemetry-replay-service` | Đăng ký vùng quan sát 2D cho phiên trình duyệt (`clientId`, `regionId`, `subMapIds[]`, `layers`: `path`, `lock`, `heatmap`) — nâng cấp từ `/apiv2/setMonitorFocus` & `/apiv2/triggerPush`. |
| `POST` | `/api/v1/replay/sessions` | `telemetry-replay-service` | Khởi tạo phiên phát lại lịch sử (TESPlay) theo khung thời gian `[startTime, endTime]`, tốc độ `speedMultiplier` (`0.5x..16x`). |

---

### 1.4. Nhóm API Nội Bộ Giữa Lõi ↔ Device Gateway (DAL)

Tách rõ **2 đường gọi** thay vì dồn toàn bộ vào 32 HTTP endpoint như `tes-http_api.yaml` cũ:
- **Đường bất đồng bộ (Async qua Message Queue):** Toàn bộ lệnh điều hướng định kỳ, tác vụ di chuyển, báo cáo telemetry 5–10 Hz.
- **Đường đồng bộ độ trễ thấp (Internal gRPC trên `:50051` + Internal REST dự phòng):** Dùng cho tác vụ cần kết quả tức thì:
  - `POST /internal/v1/devices` & `DELETE /internal/v1/devices/{deviceSn}` (thay `/device/add`, `/device/remove`, `/device/update`).
  - `POST /internal/v1/devices/{deviceSn}/emergency-stop` — Dừng khẩn cấp bỏ qua hàng đợi (SLA `< 100 ms`).
  - `POST /internal/v1/devices/{deviceSn}/map-sync` — Đẩy gói bản đồ mới xuống robot (thay `/publish/manageMapData`, timeout 15s).
  - `GET /internal/v1/devices/{deviceSn}/network-check` — Kiểm tra ping/RTT/packet loss (thay `/device/networkCheck`).
  - `POST /internal/v1/plc/{plcId}/signals/read` & `POST /internal/v1/plc/{plcId}/signals/write` — Đọc/ghi tín hiệu ngữ nghĩa đã chuẩn hóa cho mọi loại PLC (**S7 / Modbus / SLMP**), thay thế tập 18 endpoint riêng lẻ theo từng hãng PLC trong `tes-http_api.yaml`.

---

## 2. Cấu Trúc MQTT Topic (EMQX Broker)

### 2.1. Đối Chiếu & Nâng Cấp Từ `routingRule` Của Hà Đồ

| Topic Thực Tế Ở Hà Đồ (`tes-conf.yaml` & Log) | QoS Cũ | Topic Chuẩn Hóa Ở Dự Án Mới | QoS Mới | Lý Do Chuẩn Hóa |
| :--- | :---: | :--- | :---: | :--- |
| `megvii/device/report/*` | 0 | `rcs/v1/{region}/robot/{vendor}/{sn}/state` | **0** | Không chặn băng thông ở tần suất 5–10 Hz; có `headerId` tăng dần để bỏ gói cũ. |
| `megvii/device/control/*` | 2 | `rcs/v1/{region}/robot/{vendor}/{sn}/order` | **1** | Kết hợp `orderId` + `orderUpdateId` idempotent giúp giảm độ trễ bắt tay 4 bước của QoS 2 xuống 2 bước mà vẫn đảm bảo an toàn tuyệt đối. |
| `megvii/device/control_response/*` | 1 | `rcs/v1/{region}/robot/{vendor}/{sn}/order/ack` | **1** | Xác nhận tiếp nhận lệnh nhanh (phân biệt rõ với trạng thái hoàn tất). |
| `megvii/device/megbot/daemon_response/*` | 2 | `rcs/v1/{region}/robot/{vendor}/{sn}/instant` & `.../connection` | **1** | Tách lệnh tức thì (E-Stop/Pause/OTA) và trạng thái **LWT (Last Will & Testament)** phát hiện mất kết nối tức thì. |
| `megvii/plc/device/report/*` | 1 | `rcs/v1/{region}/plc/{plc_id}/{dev_id}/state` | **1** | Thống nhất định dạng JSON tín hiệu cho S7/Modbus/SLMP. |
| `megvii/plc/device/control_response/*` | 1 | `rcs/v1/{region}/plc/{plc_id}/{dev_id}/command/ack` | **1** | Đồng bộ kết quả ghi thanh ghi & mã lỗi PLC. |
| `/monitor/frame`, `megvii/monitor/*` | 0 | `rcs/v1/monitor/{region}/submap/{sub_map_id}/delta` & `.../client/{client_id}/snapshot` | **0 / 1** | Phân vùng theo `sub_map_id` giúp UI chỉ subscribe tầng đang xem; Snapshot gửi riêng cho client mới (QoS 1). |
| `/monitor/abnormal` | 0 | `rcs/v1/monitor/{region}/alarms` | **1** | Đảm bảo cảnh báo an toàn & sự cố không bị rơi gói trên màn hình điều hành. |
| `megvii/monitor/tracePlay/*` | 1 | `rcs/v1/replay/{session_id}/frame` | **1** | Tách riêng namespace phát lại theo từng phiên người dùng. |

### 2.2. Bảng Đặc Tả Đầy Đủ Cây MQTT Topic

| Nhóm | Topic Pattern | Hướng | QoS | Retain | Tần Suất / Kích Hoạt |
| :--- | :--- | :--- | :---: | :---: | :--- |
| **Kết nối & LWT** | `rcs/v1/{region}/robot/{vendor}/{sn}/connection` | Robot → GW | 1 | **Yes** | Khi kết nối (`ONLINE`) và LWT khi rớt mạng (`CONNECTIONBROKEN`). |
| **Telemetry Robot** | `rcs/v1/{region}/robot/{vendor}/{sn}/state` | Robot → GW | 0 | No | Định kỳ 100–200 ms (5–10 Hz) hoặc ngay khi đổi trạng thái/node. |
| **Bản đồ / Factsheet** | `rcs/v1/{region}/robot/{vendor}/{sn}/factsheet` | Robot → GW | 1 | **Yes** | Gửi 1 lần khi đăng ký kết nối (kích thước, tải trọng, firmware, map version). |
| **Lệnh Di Chuyển (Order)** | `rcs/v1/{region}/robot/{vendor}/{sn}/order` | GW → Robot | 1 | No | Theo từng chặng/mở rộng horizon (tương thích VDA 5050 `order`). |
| **Lệnh Tức Thì** | `rcs/v1/{region}/robot/{vendor}/{sn}/instant` | GW → Robot | 1 | No | Khi có `E_STOP`, `PAUSE`, `RESUME`, `CANCEL_ORDER`, `EXTRACT_LOG`. |
| **Xác Nhận Lệnh** | `rcs/v1/{region}/robot/{vendor}/{sn}/ack` | Robot → GW | 1 | No | Ngay sau khi robot kiểm tra hợp lệ `order` hoặc `instant`. |
| **Trạng Thái PLC / Thiết Bị Tĩnh** | `rcs/v1/{region}/plc/{plc_id}/{dev_id}/state` | GW → Core/Mon | 1 | **Yes** | Khi tín hiệu PLC thay đổi (edge-triggered) + heartbeat mỗi 2s. |
| **Lệnh PLC / Thiết Bị Tĩnh** | `rcs/v1/{region}/plc/{plc_id}/{dev_id}/command` | Core → GW | 1 | No | Khi gọi thang nâng, mở cửa tự động, bật đèn 3 màu, chạy băng tải. |
| **2D Live Delta** | `rcs/v1/monitor/{region}/submap/{sub_map_id}/delta` | TeleSvc → Web UI | 0 | No | 5 FPS (200 ms), chỉ gửi thiết bị/pod/khóa thay đổi. |
| **2D Full Snapshot** | `rcs/v1/monitor/client/{client_id}/snapshot` | TeleSvc → Web UI | 1 | No | Khi client gọi `/api/v1/monitor/focus` hoặc đồng bộ lại sau mất gói. |
| **Cảnh Báo Thời Gian Thực** | `rcs/v1/monitor/{region}/alarms` | TeleSvc → Web UI | 1 | No | Ngay khi phát sinh hoặc xử lý xong sự cố/cửa an toàn. |
| **Replay Stream** | `rcs/v1/replay/{session_id}/frame` | TeleSvc → Replay UI | 1 | No | Theo nhịp thời gian phát lại đã chọn (`0.5x..16x`). |

### 2.3. Chuẩn Payload JSON Chi Tiết

#### A. Lệnh Di Chuyển & Hành Động Robot (`.../order` — Chuẩn VDA 5050 tương thích)
```json
{
  "headerId": 10482,
  "timestamp": "2026-12-08T02:36:01.105Z",
  "version": "2.0.0",
  "traceId": "4bf92f3577b34da6a3ce929d0e0e4736",
  "orderId": "STEP_9981203",
  "orderUpdateId": 3,
  "zoneSetId": "MAP_REG1_V3",
  "nodes": [
    {
      "nodeId": "N_1001_042",
      "sequenceId": 0,
      "released": true,
      "nodePosition": { "x": 12.400, "y": 8.200, "theta": 0.0, "mapId": "1001" },
      "actions": []
    },
    {
      "nodeId": "N_1001_043",
      "sequenceId": 2,
      "released": true,
      "nodePosition": { "x": 13.600, "y": 8.200, "theta": 0.0, "mapId": "1001" },
      "actions": [
        {
          "actionId": "ACT_9981203_01",
          "actionType": "DROP_LOAD",
          "blockingType": "HARD",
          "actionParameters": [
            { "key": "containerId", "value": "PALLET_009421" },
            { "key": "podFaceDeg", "value": 90.0 }
          ]
        }
      ]
    },
    {
      "nodeId": "N_1001_044",
      "sequenceId": 4,
      "released": false,
      "nodePosition": { "x": 14.800, "y": 8.200, "theta": 0.0, "mapId": "1001" },
      "actions": []
    }
  ],
  "edges": [
    {
      "edgeId": "E_042_043",
      "sequenceId": 1,
      "released": true,
      "startNodeId": "N_1001_042",
      "endNodeId": "N_1001_043",
      "maxSpeed": 1.2,
      "orientationType": "TANGENTIAL"
    },
    {
      "edgeId": "E_043_044",
      "sequenceId": 3,
      "released": false,
      "startNodeId": "N_1001_043",
      "endNodeId": "N_1001_044",
      "maxSpeed": 1.0
    }
  ]
}
```
> **Ý nghĩa của `released: true | false` (Base vs Horizon):** Các nút/cạnh có `released = true` đã được `traffic-routing-engine` cấp khóa độc quyền (Base) — robot được phép chạy tới. Các nút có `released = false` là phần dự kiến (Horizon) để robot tối ưu mượt vận tốc và hiển thị đường dự kiến trên UI 2D nhưng **tuyệt đối phải dừng trước nút chưa release**.

#### B. Báo Cáo Trạng Thái Robot (`.../state`)
```json
{
  "headerId": 88421,
  "timestamp": "2026-12-08T02:36:01.300Z",
  "deviceId": "PS_014",
  "deviceClass": "PALLET_SHUTTLE",
  "orderId": "STEP_9981203",
  "orderUpdateId": 3,
  "lastNodeId": "N_1001_042",
  "lastNodeSequenceId": 0,
  "driving": true,
  "paused": false,
  "operatingMode": "AUTOMATIC",
  "position": { "subMapId": "1001", "x": 12.850, "y": 8.200, "z": 1, "theta": 0.02, "vx": 1.15, "vy": 0.0 },
  "battery": { "soc": 78, "voltage": 51.4, "charging": false, "temperatureC": 32.5 },
  "loads": [
    { "containerId": "PALLET_009421", "barcode": "PLT-2026-009421", "weightKg": 620.0 }
  ],
  "safetyState": { "eStop": "NONE", "fieldViolation": false },
  "actionStates": [
    { "actionId": "ACT_9981203_01", "actionStatus": "WAITING" }
  ],
  "errors": []
}
```

#### C. Trạng Thái Thang Nâng / Thiết Bị PLC Chuẩn Hóa (`.../plc/{plc_id}/{dev_id}/state`)
*(Ánh xạ trực tiếp từ các thanh ghi `12288..12384` của `megviiElevator` trong `hub-connecter-init.sql`)*:
```json
{
  "timestamp": "2026-12-08T02:36:01.500Z",
  "plcId": "PLC_ELE_01",
  "deviceId": "ELEVATOR_01",
  "deviceClass": "ELEVATOR",
  "lifeCounter": 40921,
  "systemStatus": "STANDBY",
  "runningStatus": "IDLE",
  "mode": "AUTOMATIC",
  "currentLayer": 3,
  "coordinateMm": 7400,
  "velocityMms": 0,
  "haveCargo": false,
  "haveVehicle": false,
  "leftGuardOpen": true,
  "rightGuardOpen": false,
  "interactiveStatus": "READY_LOAD",
  "runningWorkId": 0,
  "finishedWorkId": 51208,
  "alarmActive": false,
  "alarmCodes": []
}
```

#### D. Khung Hình 2D Giám Sát Thời Gian Thực (`.../monitor/.../delta` & `.../snapshot`)
*(Kế thừa và tinh gọn cấu trúc thực tế từ `/monitor/frame` trong log `tes/info.log`)*:
```json
{
  "msgType": "delta",
  "seq": 91024,
  "timestamp": "2026-12-08T02:36:01.400Z",
  "regionId": "REG_PS_01",
  "subMapId": "1001",
  "mapVersion": 3,
  "move": {
    "devices": {
      "PS_014": { "x": 12.85, "y": 8.20, "theta": 0.02, "state": "BUSY", "soc": 78, "podId": "PALLET_009421" }
    },
    "containers": {
      "PALLET_009421": { "posType": "ON_DEVICE", "carrierId": "PS_014", "x": 12.85, "y": 8.20, "theta": 0.02 }
    },
    "traffic": {
      "PS_014": {
        "reservedNodes": ["N_1001_042", "N_1001_043"],
        "plannedNodes": ["N_1001_044", "N_1001_045"],
        "blockedBy": null
      }
    }
  },
  "statusChanges": {
    "nodes": {},
    "stations": { "ST_OUT_L1_02": { "interactiveStatus": "READY_UNLOAD" } }
  }
}
```

### 2.4. Phân Quyền MQTT ACL & Bảo Mật EMQX
- Bật **TLS 1.3** (`:8883` cho thiết bị, `:8084` WSS cho trình duyệt) và xác thực JWT / Client Certificate tại EMQX.
- Quy tắc ACL bắt buộc:
  - Robot có `clientid = {sn}` **chỉ được Publish** lên `rcs/v1/+/robot/+/{sn}/(state|ack|connection|factsheet)` và **chỉ được Subscribe** `rcs/v1/+/robot/+/{sn}/(order|instant)`.
  - Trình duyệt Web UI **chỉ được Subscribe** `rcs/v1/monitor/...` và `rcs/v1/replay/{own_session_id}/...`; **cấm tuyệt đối Publish** vào nhánh `robot/*` hoặc `plc/*`.

---

## 3. Kiến Trúc Message Queue Nội Bộ (NSQ / NATS JetStream)

Để khắc phục hạn chế cụm Hetu cũ (có sẵn `nsqd`/`nsqlookupd` ở tầng infra nhưng `tes` và `hub-connecter` lại giao tiếp đồng bộ dày đặc qua HTTP callback & bảng DB), kiến trúc mới định nghĩa bộ **Event Bus Topics & Channels** chuẩn hóa chạy trên **NSQ** (hoặc **NATS JetStream / Kafka** nếu cần strict partition ordering ở quy mô > 500 robot):

### 3.1. Danh Mục Topic & Consumer Channels

| MQ Topic | Producer | Consumer Channels (Service) | Ordering Key | Chính Sách Giao & Retention |
| :--- | :--- | :--- | :--- | :--- |
| `map.version.changed` | `map-topology-service` | `traffic-engine-ch`, `fleet-dispatch-ch`, `telemetry-ch` | `region_id` | At-least-once, phát khi publish/rollback map hoặc đổi trạng thái cấm node. |
| `task.lifecycle.events` | `order-task-orchestrator` | `webhook-dispatcher-ch`, `plugin-workflow-ch`, `telemetry-ch` | `task_id` | Xuất từ Transactional Outbox; giữ thứ tự chuyển trạng thái Task. |
| `task.step.ready` | `order-task-orchestrator` | `fleet-dispatch-ch` | `region_id` | Bước đã thỏa mãn mọi `step_dependency`, sẵn sàng gán xe. |
| `dispatch.step.assigned` | `fleet-dispatch-service` | `traffic-engine-ch`, `orchestrator-ch` | `device_id` | Giao bước cho 1 thiết bị cụ thể để Traffic Engine lập lộ trình và cấp khóa. |
| `device.command.dispatch` | `traffic-routing-engine` / `orchestrator` | `device-gateway-ch` | `device_id` | Lệnh nguyên tử (`NAVIGATE`, `ACTION`, `PLC_WORK`) kèm `package_id` + `seq`. |
| `device.command.feedback` | `device-gateway` | `traffic-engine-ch`, `orchestrator-ch`, `telemetry-ch` | `device_id` | ACK, Executing, Completed, Failed/Timeout của lệnh. |
| `device.telemetry.state` | `device-gateway` | `traffic-engine-ch`, `fleet-dispatch-ch`, `telemetry-ch` | `device_id` | Luồng trạng thái chuẩn hóa 5–10 Hz từ mọi loại robot & PLC (cho phép drop stale frame theo `header_id`). |
| `safety.interlock.events` | `device-gateway` / `traffic-routing-engine` | `traffic-engine-priority-ch`, `orchestrator-ch`, `alarm-ch` | `safe_area_id` | Kênh ưu tiên cao cho sự kiện cửa an toàn, E-Stop, va chạm. |
| `alarm.lifecycle.events` | Mọi service lõi & DAL | `alarm-aggregator-ch`, `telemetry-ch`, `alert-notifier-ch` | `device_id` | Hợp nhất sự cố thiết bị/hệ thống, kích hoạt trích xuất log tự động & đẩy thông báo. |

### 3.2. Message Envelope & Quy Tắc Đảm Bảo Độ Tin Cậy

Mọi message đẩy lên Message Queue bắt buộc bọc trong envelope chuẩn:

```json
{
  "msgId": "0193a8c4-5d2e-7b91-a240-9f12bc841e01",
  "schemaVersion": "1.0",
  "eventType": "device.command.dispatch",
  "partitionKey": "PS_014",
  "seq": 4821,
  "traceId": "4bf92f3577b34da6a3ce929d0e0e4736",
  "producedAt": "2026-12-08T02:36:01.090Z",
  "producer": "traffic-routing-engine-01",
  "ttlMs": 15000,
  "payload": {}
}
```

- **Chống xử lý lặp (Consumer Idempotency):** Mọi consumer xử lý lệnh/trạng thái kiểm tra `msgId` (hoặc cặp `(package_id, package_seq)`) trong Redis/DB trước khi thay đổi trạng thái.
- **Chống gói cũ (Stale Telemetry Rejection):** Đối với `device.telemetry.state`, consumer so sánh `(device_id, header_id / producedAt)` với giá trị mới nhất trong bộ nhớ — bỏ qua ngay các gói đến trễ hơn để không bao giờ kéo lùi vị trí khóa giao thông của robot.
- **Hạn sử dụng lệnh (`ttlMs`) & DLQ:** Lệnh điều hướng quá hạn `ttlMs` chưa được gửi đi sẽ bị `device-gateway` từ chối và báo `COMMAND_EXPIRED` về `device.command.feedback` thay vì gửi lệnh cũ nguy hiểm xuống robot; các sự kiện nghiệp vụ lỗi xử lý quá 5 lần được đẩy sang `<topic>.dlq` để giám sát và phát lại thủ công.
