# Virtual AMR — Trình giả lập Robot AMR (SEER/RBK Protocol)

Trình giả lập AMR độc lập viết bằng Golang, mô phỏng đầy đủ giao thức TCP binary (`0x5A 0x01`, 5 cổng `19204–19210`), luồng UDP SLAM protobuf (`19301`), động học di chuyển 50Hz trên bản đồ `.smap` thật, raycast LiDAR 2D, API tiêm lỗi (Fault Injection) và giao diện Web 2D Visualizer.

Tương thích 100% với `control AMR`, `coordination` và `app_AMR` mà **không cần sửa code** các dự án hiện có.

---

## 1. Chạy nhanh trên máy (1 AMR ảo)

```powershell
cd e:\Huy\golang_AMR\virtual_amr
go run ./cmd/virtual-amr
```

Mặc định AMR ảo sẽ:
- Nạp bản đồ `maps/rd0202.json` và đứng tại trạm `LM1` (pin `85%`, đã định vị, motor bật sẵn).
- Lắng nghe 5 cổng TCP chuẩn: `19204` (Status), `19205` (Control), `19206` (Navigation), `19207` (Config), `19210` (Other + Push).
- Mở giao diện Web 2D Visualizer & Fault Injection tại: **http://localhost:18080**

Tuỳ chỉnh nhanh bằng CLI flag:
```powershell
go run ./cmd/virtual-amr -id VAMR-002 -map rd0202 -station LM10 -time-scale 2.0 -admin-port 18081 -port-offset 100
```

### Kết nối từ `control AMR`
Chỉ cần chỉnh trong `control AMR/.env`:
```env
ROBOT_IP=127.0.0.1
ROBOT_ID=127.0.0.1
ROBOT_STATUS_PORT=19204
ROBOT_CONTROL_PORT=19205
ROBOT_NAVIGATION_PORT=19206
ROBOT_CONFIG_PORT=19207
ROBOT_OTHER_PORT=19210
ROBOT_PUSH_PORT=19210
SLAM_UDP_PORT=19301
```
Sau đó chạy `control AMR` như bình thường.

---

## 2. Chạy bằng Docker

### Chạy 1 AMR ảo:
```powershell
docker compose up -d --build
```

### Chạy đội xe 3 AMR ảo + 3 `control AMR` + EMQX (test `coordination`):
```powershell
docker compose -f docker-compose.fleet.yml up -d --build
```
- Web 2D Visualizer của 3 robot: `http://localhost:18081`, `18082`, `18083`
- REST API của 3 `control AMR`: `http://localhost:8081`, `8082`, `8083`
- EMQX MQTT Broker: `localhost:1883` (`admin` / `123`), Dashboard `http://localhost:18090`
- 3 Robot IDs trong MQTT: `172.28.0.11`, `172.28.0.12`, `172.28.0.13`

---

## 3. Admin REST API & Tiêm lỗi (Fault Injection)

| Method | Endpoint | Mô tả |
|---|---|---|
| `GET` | `/sim/api/state` | Trạng thái toàn bộ robot, kết nối TCP, cấu hình lỗi mạng |
| `GET` | `/sim/api/map` | Bản đồ đang nạp (tường, trạm, đường cong) |
| `POST` | `/sim/api/map/switch` | Đổi map (`{"map_name": "anhtu_test"}`) |
| `POST` | `/sim/api/pose` | Teleport tới trạm hoặc tọa độ (`{"station": "LM5"}` hoặc `{"x":0,"y":0,"angle":0}`) |
| `POST` | `/sim/api/navigate` | Điều hướng nhanh (`{"action":"go","target_id":"LM17"}` / `pause` / `resume` / `cancel` / `stop`) |
| `POST` | `/sim/api/battery` | Chỉnh pin/sạc (`{"level": 0.25, "charging": true}`) |
| `POST` | `/sim/api/speed-scale` | Tua tốc độ mô phỏng (`{"scale": 5.0}`) |
| `POST` | `/sim/api/slam` | Bật/tắt phát UDP SLAM (`{"enable": true, "slam_type": 2}`) |
| `POST` | `/sim/api/faults/block` | Ép trạng thái vật cản (`{"blocked": true, "reason": 1}`) |
| `POST` | `/sim/api/faults/emergency` | Bật/tắt E-stop (`{"emergency": true, "soft_emc": false}`) |
| `POST/DELETE` | `/sim/api/faults/alarm` | Tiêm/xóa lỗi (`{"level":"error","code":"52900","desc":"..."}`) |
| `GET/POST` | `/sim/api/faults/task-desync` | Tiêm lỗi lệch pha `1100`/`1110` (`{"desync_stop_legs": true, "sticky_active_legs": false}`) |
| `GET/POST` | `/sim/api/faults/hw-estop-policy` | Công tắc hủy nhiệm vụ khi dừng cứng (`{"cancel_task_on_hw_estop": true}`, mặc định `false` giữ nguyên nhiệm vụ để kiểm tra khắc nghiệt) |
| `POST/DELETE` | `/sim/api/obstacles` | Đặt/xóa vật cản ảo trên map (tương tác thật với LiDAR & Auto-Block) |
| `POST` | `/sim/api/network` | Giả lập lag / rớt gói (`{"latency_ms": 300, "drop_rate": 0.05}`) |
| `POST` | `/sim/api/network/disconnect` | Ngắt cưỡng bức kết nối TCP để test auto-reconnect |

---

## 4. Chạy bộ kiểm thử tự động

```powershell
go test -v -race ./...
```
