# Smart Factory Platform — Điều khiển thiết bị đa hãng (RCS / WCS / WES)

Nền tảng Go điều khiển nhiều hãng thiết bị (Shuttle, AMR/AGV, AS/RS, thang máy, băng tải, cửa) qua **một ngôn ngữ chuẩn duy nhất**. Thiết kế dựa trên khảo sát chỉ-đọc hệ thống Megvii Hetu và kiến trúc đa hãng của dự án (`docs/01`–`09`).

**Trạng thái:** Bước 1–3 đã có code chạy và test được (SDK adapter, shuttle ảo, AS/RS S7, safety E-Stop, registry, REST API, Spatial Engine bản đồ 3 tầng + OpenAPI 3 + Ops Console 2D). Các bước 4–6 còn ở mức thiết kế.

---

## 1. Kiến trúc (một hình)

```mermaid
flowchart TB
    subgraph UI["Giao dien (web/ops-console - da co)"]
        Ops["Ops Console 2D - React + PixiJS (:3000)"]
    end

    subgraph Core["Edge Core - Go, chay offline duoc tai xuong"]
        API["core-api - REST + registry (:8080)"]
        Safe["safety-supervisor - E-Stop fast path"]
        Spatial["spatial-engine - Map DB + Affine + SafeArea (:8081)"]
        Later["Traffic / Workflow (Buoc 4-5, chua co code)"]
    end

    subgraph Bus["Canonical Event Bus"]
        MQTT["EMQX MQTT - topic factory/v1/..."]
    end

    subgraph Adapters["Adapter - 1 tien trinh moi hang, dung pkg/adaptersdk"]
        Sim["adapter-virtual-shuttle - da co"]
        Gantry["adapter-asrs-gantry - S7 DB999, da co"]
        Vda["adapter VDA 5050 / OPC-UA / Modbus - sau"]
    end

    subgraph Dev["Thiet bi"]
        Plc["PLC S7 / Modbus"]
        Veh["Shuttle / AMR / AGV"]
    end

    subgraph Store["Ha tang dung chung - Docker Compose"]
        PG[("PostgreSQL + Timescale")]
        RD[("Redis")]
        NATS["NATS JetStream"]
        MIN[("MinIO")]
    end

    Ops --> API
    Ops --> Spatial
    API <--> MQTT
    Safe <--> MQTT
    Later <--> MQTT
    MQTT <--> Sim
    MQTT <--> Gantry
    MQTT <--> Vda
    Gantry --> Plc
    Vda --> Veh
    Spatial --> PG
    Later -.-> RD
    Later -.-> NATS
    API -.-> MIN
```

**Hai mặt phẳng, không trộn lẫn:**

| Mặt phẳng | Độ trễ | Thành phần | Nơi chạy |
| :-- | :-- | :-- | :-- |
| Micro real-time | `< 20 ms` (E-Stop `< 100 ms`) | Traffic, Spatial, Safety | RAM + Redis, không qua Temporal |
| Macro workflow | giây–phút | Workflow liên hãng, Saga, retry | Temporal (Bước 5) |

### Luồng một lệnh và một E-Stop

```mermaid
sequenceDiagram
    participant U as Operator
    participant A as core-api
    participant B as MQTT bus
    participant D as Adapter
    participant S as safety-supervisor

    U->>A: POST /devices/SH1/commands
    A->>B: factory/v1/S/Z/shuttle/SH1/cmd
    B->>D: command
    D->>B: .../ack  rồi  .../telemetry
    U->>A: POST /zones/Z/estop
    A->>B: factory/v1/S/Z/safety/trigger
    B->>S: trigger
    S->>B: factory/v1/S/Z/safety/estop
    B->>D: estop
    D->>B: telemetry stopped=true
    S->>B: factory/v1/S/Z/safety/result
```

---

## 2. Công nghệ

| Lớp | Chọn | Ghi chú |
| :-- | :-- | :-- |
| Backend | Go ≥ 1.23, `net/http` stdlib, `log/slog` | Một module `smartfactory`, ít dependency |
| Bus thiết bị | EMQX 5 (MQTT 3.1.1, QoS 1) | Client `eclipse/paho.mqtt.golang` |
| Bus nội bộ | NATS JetStream | Dành cho Bước 3+ |
| CSDL | PostgreSQL 16 + TimescaleDB (JSONB), Redis 7 | Không dùng PostGIS cho kho trong nhà |
| Lưu file | MinIO | Bản đồ, firmware, log |
| Workflow / luật | Temporal Go SDK, Google CEL | Bước 5 |
| Web | React + TypeScript + PixiJS (2D) | Three.js chỉ làm viewer 3D sau này |
| Hạ tầng | Docker Compose (1 server < 30 xe), K3s khi mở rộng | Dev trên PC, cache và data ở `E:\` |

---

## 3. Cấu trúc thư mục & Quy tắc đặt code (Bắt buộc)

Mọi code mới — do người hay AI sinh — **phải đặt đúng vị trí theo cây thư mục dưới đây**, không tạo thư mục ngoài chuẩn:

```text
cmd/                             # Entry point (1 thư mục = 1 binary = 1 container)
  core-api/                      # REST API + device registry (:8080)
  safety-supervisor/             # Giám sát an toàn & E-Stop fast path
  spatial-engine/                # Bản đồ 3 tầng PostgreSQL + Affine 6-DOF (:8081)
  adapter-asrs-gantry/           # Adapter thiết bị 1: AS/RS Gantry PLC S7 (DB999)
  adapter-seer/                  # Adapter thiết bị 2: AMR bộ điều khiển SEER/RBK (TCP 5 cổng)
  adapter-virtual-shuttle/       # Adapter thiết bị 3: Shuttle ảo
  # Thêm hãng mới: cmd/adapter-<hãng-hoặc-thiết-bị>/

pkg/                             # Thư viện nền dùng chung — THUẦN giao thức & SDK
  canonical/                     # Ngôn ngữ chung: Command, Telemetry, Ack, Status, Topic
  bus/{membus,mqttbus}/          # Kênh truyền tin (in-memory cho test | EMQX cho thật)
  adaptersdk/                    # THUẦN SDK (chỉ adapter.go + runner.go, CẤM nhét driver/simulator)

internal/                        # Code nội bộ platform (không import từ repo ngoài)
  api/  registry/  safety/  spatial/ # Lõi điều phối (sau thêm traffic/, workflow/)
  platform/{config,health}/      # Hạ tầng dùng chung (env config, /healthz)
  adapters/                      # DRIVER THIẾT BỊ THẬT — 1 thư mục = 1 hãng/thiết bị
    asrs/                        # Driver Siemens S7 DB999 cho AS/RS Gantry
    seer/                        # Driver TCP nhị phân 0x5A 0x01 cho AMR SEER/RBK (không gọi spatial)
    # Thêm hãng mới: internal/adapters/<tên-hãng>/ (VD: megvii/, vda5050/, elevator/)

simulators/                      # TOÀN BỘ THIẾT BỊ ẢO — 1 thư mục = 1 thiết bị giả lập
  shuttle/                       # Xe Shuttle ảo (Goroutine, cùng go.mod)
  asrs-plc/                      # Tủ PLC Siemens S7 DB999 ảo (go.mod riêng, Web :8090, S7 :1102)
  seer-amr/                      # Robot AMR SEER/RBK ảo (go.mod riêng, TCP 19204–19210, Admin 127.0.0.1:18080 chỉ bật ở profile dev)
  # Thêm thiết bị ảo: simulators/<tên-thiết-bị>/

web/                             # GIAO DIỆN WEB — tách riêng hoàn toàn khỏi mã Go
  ops-console/                   # React + TypeScript + PixiJS 2D (:3000 Docker / :5173 dev)

api/                             # ĐẶC TẢ HỢP ĐỒNG API (OpenAPI 3, không gắn dependency vào go.mod)
  openapi/                       # Mỗi service có 1 file YAML (VD: spatial-engine.yaml, kiểm tra khớp 1-1 bằng test)

test/                            # Test cấp hệ thống
  testutil/                      # Helper test dùng chung (Eventually, Collector)
  e2e/                           # Test liên service trên membus (không cần Docker)
  integration/                   # Test thật với EMQX / PostgreSQL / PLC S7 (build tag: integration)

deploy/                          # docker-compose.yml (gồm Swagger UI offline ở profile dev :8082), Dockerfile, postgres/init
scripts/                         # env.ps1 (đặt cache Go/data sang ổ E:)
docs/                            # Tài liệu thiết kế 01..12
```

### Bảng kiểm nhanh trước khi tạo file mới

| Bạn muốn thêm gì? | Đặt ĐÚNG vào đây | CẤM đặt ở đây |
| :--- | :--- | :--- |
| Hợp đồng lệnh / telemetry / topic mới | `pkg/canonical/` | Trong `internal/adapters/*` |
| Logic chung cho mọi adapter (LWT, Ack, Watchdog) | `pkg/adaptersdk/` | Copy lặp lại trong từng adapter |
| Driver / codec kết nối phần cứng 1 hãng mới | `internal/adapters/<tên>/` + `cmd/adapter-<tên>/` | Nằm rời ở `internal/<tên>/` hoặc trong `pkg/` |
| Bộ giả lập thiết bị / PLC ảo mới | `simulators/<tên>/` | Trong `pkg/adaptersdk/`, `internal/`, hay `tools/` |
| Service lõi mới (`spatial`, `traffic`, `workflow`) | `internal/<tên>/` + `cmd/<tên>-engine/` | Trộn vào `internal/api/` hoặc `internal/adapters/` |
| Giao diện Web (Bước 2–3) | `web/ops-console/` | Trong `cmd/` hay `pkg/` |
| Đặc tả REST API (OpenAPI 3) | `api/openapi/<tên-service>.yaml` | Sinh từ annotation hoặc thêm thư viện Swagger vào `go.mod` |
| Test unit / Test liên service / Test hạ tầng thật | Cạnh file `*_test.go` / `test/e2e/` / `test/integration/` | Bỏ qua không viết test |

---

## 4. Bộ nguyên tắc khi code tiếp

### Kiến trúc & phụ thuộc
1. **Adapter là tiến trình riêng**, giao tiếp qua bus. Không dùng Go `plugin`/`.so` (không chạy trên Windows, dễ vỡ).
2. **Mỗi hãng/thiết bị 1 thư mục độc lập — không import chéo nhau.** Driver nằm trong `internal/adapters/<tên>/`, binary trong `cmd/adapter-<tên>/`; không adapter nào được import adapter khác.
3. **Hướng phụ thuộc một chiều tuyệt đối:** `cmd` → `internal` / `simulators` → `pkg`. Cấm `pkg` import `internal` hoặc `simulators`; `pkg/canonical` không import package nào khác trong repo.
4. **Tách sạch SDK khỏi Simulator:** `pkg/adaptersdk` chỉ chứa `Adapter` interface và `Runner` (test nội bộ bằng stub tại chỗ); mọi thiết bị ảo phải nằm trong `simulators/<tên>/`.
5. **Vòng lặp thời gian thực không đi qua Temporal hay DB.** Khóa giao thông, tìm đường, E-Stop chạy trong RAM/Redis.
6. **Edge-first:** mọi thứ điều khiển chạy được khi mất mạng lên Central.
7. **Không tạo thư mục/code thừa:** chỉ tạo package mới khi tới phase cần dùng; không tạo thư mục rỗng hay code "để sau".

### Giao thức & dữ liệu
8. Topic duy nhất: `factory/v1/{site}/{zone}/{class}/{id}/{cmd|telemetry|ack|status}` và `factory/v1/{site}/{zone}/safety/{trigger|estop|result}`. Dựng topic **chỉ** qua `canonical.DeviceRef.Topic` / `canonical.ZoneTopic`; không nối chuỗi tay.
9. Mọi message là struct trong `pkg/canonical`, JSON `camelCase`, có `ts` UTC. Đổi cấu trúc phá vỡ tương thích = tăng `v1` → `v2`, không sửa ngầm.
10. Mỗi lệnh có `commandId` duy nhất; adapter **luôn** trả `ack` (chấp nhận hoặc từ chối kèm lý do).
11. Presence: `status` retained + LWT (`adaptersdk.WillFor`). Device ID duy nhất toàn nền tảng.
12. Đơn vị: tọa độ **mm**, thời gian UTC, tên trường nêu đơn vị khi không hiển nhiên (`xMm`, `yMm`, `zMm`, `elapsedMs`).

### An toàn (không được thỏa hiệp)
13. **E-Stop là fast path:** adapter dừng/hủy thiết bị trước, publish telemetry ngay sau đó, không chờ nhịp định kỳ, không qua hàng đợi thường.
14. E-Stop **latch** cho tới khi nhận `RESUME` tường minh.
15. Thiết bị im lặng quá `StaleAfter`, OFFLINE, hoặc đang còn chuyển động không được báo là `stopped=true` — phải hiện trung thực trong `Pending`/báo cáo.
16. Với PLC thật: bắt buộc có watchdog/heartbeat (`Clock 1Hz` echo), ghi tham số tọa độ trước khi bật bit kích lệnh cạnh lên, poll không quá gắt với PLC thật (≥ 200 ms), chỉ **một** adapter được ghi một PLC (Redis lease khi chạy HA).

### Chất lượng code & kiểm thử
17. Mỗi package có `*_test.go` cạnh nó; mỗi tính năng liên package có 1 kịch bản trong `test/e2e/` chạy trên `membus` (không cần Docker).
18. Test không dùng `time.Sleep` để chờ kết quả — dùng `testutil.Eventually`. Không dựa vào độ phân giải đồng hồ hệ điều hành (xem `seq` trong `internal/safety`).
19. `go vet ./...`, `go test ./...` và `go build ./cmd/...` phải xanh 100% trước khi kết thúc lượt code. Lỗi luôn bọc bằng `%w`, không nuốt lỗi trừ khi có chú thích lý do.
20. Cấu hình qua biến môi trường (`internal/platform/config`), không hard-code IP/mật khẩu; `.env` không commit.
21. Dependency mới phải có lý do rõ; ưu tiên stdlib; simulator nặng dùng `go.mod` riêng trong `simulators/<tên>/` để không làm phình `go.mod` của lõi. Đặc tả REST API đặt tại `api/openapi/<service>.yaml`, có test đối chiếu 1-1 với danh sách route đã đăng ký (không thêm thư viện Swagger/YAML vào `go.mod`) và xem qua container Swagger UI offline ở profile `dev`.

### Môi trường
22. Ổ `C:\` hạn chế dung lượng: luôn `. .\scripts\env.ps1` trước khi chạy `go`/`docker` (cache và dữ liệu sang `E:\`).
23. **Hetu VM chỉ đọc.** Không sửa file/dịch vụ trên máy ảo, không đảo ngược nhị phân của Megvii; thiết kế theo hành vi quan sát được và chuẩn công khai (VDA 5050).

---

## 5. Chạy thử

```powershell
. .\scripts\env.ps1
go test ./...                                   # unit + e2e, không cần Docker
Copy-Item deploy\.env.example deploy\.env       # đổi mật khẩu, bỏ # ở DATA_ROOT
docker compose -f deploy/docker-compose.yml --env-file deploy/.env up -d
docker compose -f deploy/docker-compose.yml --env-file deploy/.env --profile apps up -d --build
docker compose -f deploy/docker-compose.yml --env-file deploy/.env --profile apps --profile dev up -d  # bật thêm Swagger UI (:8082) và AMR Admin UI (127.0.0.1:18080)
go test -tags integration ./test/integration/...   # cần EMQX, PostgreSQL và/hoặc simulators/asrs-plc
go test -tags integration -v -run TestSEERAMR ./test/integration/...  # tự khởi chạy simulators/seer-amr cục bộ, không cần Docker
```

### Tạo file `bindings` cho `adapter-seer` từ bản đồ 3 tầng (không gọi `spatial-engine` lúc chạy)

`adapter-seer` đọc file ánh xạ `locationId -> vendorStationId` cục bộ (`SEER_BINDINGS_FILE`, mẫu tại [deploy/config/seer-bindings.json](./deploy/config/seer-bindings.json)) và **không** gọi API `spatial-engine` khi thực thi lệnh.

1. Lấy bản đồ đang hoạt động của kho từ `spatial-engine`:
   ```powershell
   Invoke-RestMethod http://localhost:8081/api/v1/warehouses/WH01/map/active | ConvertTo-Json -Depth 10
   ```
2. Trong JSON trả về, đọc `version` (ghi vào `mapVersion`), chọn lớp AMR SEER cần chạy trong `deviceLayers[]` lấy `layerId`, và trích mảng `bindings[]` (`locationId` ↔ `vendorStationId` tương ứng mã trạm `LM*` trên bản đồ xe):
   ```json
   {
     "mapVersion": 1,
     "layerId": "layer-amr-seer",
     "bindings": [
       { "locationId": "PORT-HANDOVER-01", "vendorStationId": "LM1" },
       { "locationId": "AMR-STN-04", "vendorStationId": "LM17" }
     ]
   }
   ```
3. Đặt đúng `SEER_BINDINGS_FILE`, `SEER_MAP_VERSION` và `SEER_LAYER_ID` khớp với file trên. Nếu `mapVersion` hoặc `layerId` sai lệch, adapter từ chối nạp bản mới và giữ bản gần nhất hợp lệ trong `SEER_BINDINGS_CACHE_FILE` (hoặc từ chối mọi lệnh `MOVE` nếu chưa có bản hợp lệ).
4. Chính sách bền trạng thái của `adapter-seer` (`SEER_STATE_FILE`):
   - Ghi trước (write-ahead + `fsync`) `commandId` với trạng thái `UNKNOWN` **trước** khi gửi lệnh chuyển động `3051`; khi còn lệnh `UNKNOWN` chưa đối chiếu được qua `1110`, adapter **từ chối mọi lệnh `MOVE` mới**, liên tục đọc `1110` để đối chiếu và phát cảnh báo `COMMAND_DELIVERY_UNKNOWN` (`status=ERROR`, `jobState=UNKNOWN`) lên Core (chỉ tự chốt sang `ACCEPTED` khi `1110` xác nhận xe đang chạy đúng trạm đích, hoặc giải tỏa bằng lệnh `CANCEL`/`STOP` tường minh trong khi vẫn giữ `commandId` cũ để chống gửi trùng).
   - Danh sách `commandId` đã xử lý được giới hạn theo kích thước và thời gian lưu (`SEER_MAX_SEEN_COMMANDS`, mặc định `512`; `SEER_SEEN_CMD_TTL_HOURS`, mặc định `24`).
   - File trạng thái thiếu hoặc hỏng sẽ khởi động ở trạng thái chốt E-Stop mềm (`6004`, **không** phải dừng khẩn cấp phần cứng đạt chuẩn an toàn SIL/PLe) cho tới khi nhận lệnh `RESUME` tường minh và đọc lại `1012` xác nhận không còn `emergency`/`driver_emc`.
   - Khi khởi động lại hoặc nối lại lúc xe đang chạy nhiệm vụ, adapter chỉ đọc `1110`/`1100`, báo trung thực `stopped=false` và không tự phát lệnh chuyển động hay dừng ngầm.
   - Kênh ưu tiên riêng trên cổng điều hướng (`19206` cho `3001`/`3003`) mặc định bật (`SEER_PRIORITY_CONN=true`); đặt `SEER_PRIORITY_CONN=false` để gom về một kết nối duy nhất nếu xe thật giới hạn số kết nối mỗi cổng.
   - Bảng mã `task_status` (nguồn: giao thức SEER/RBK TCP API `1020`/`1100`/`1110` và bộ giả lập [simulators/seer-amr/internal/sim/state.go](./simulators/seer-amr/internal/sim/state.go)):
     - **Chưa kết thúc (chặn `MOVE` mới):** `1` (`WAITING`), `2` (`RUNNING`), `3` (`SUSPENDED`/tạm dừng), và mọi mã lạ ngoài `0..6`.
     - **Đã kết thúc (cho phép `MOVE` mới):** `0` (`NONE`), `4` (`COMPLETED`), `5` (`FAILED`), `6` (`CANCELED`).
     - Khi `1100` (`task_status`) và `1110` (`task_status_list`) mâu thuẫn (`1100` đã kết thúc nhưng `1110` còn leg đang chạy), adapter gửi `3003` dọn nhiệm vụ tồn đọng rồi đọc lại tới khi cả hai cùng báo trống và `is_stop=true`; nếu vẫn không dọn được thì từ chối `MOVE` và ghi cả hai trạng thái vào lý do `Ack`.
     - Khi kích hoạt `EmergencyStop`, adapter gửi `6004` + `2000` ngay trước và làm mới `Stopped`, sau đó gửi `3003` bất đồng bộ trên kênh ưu tiên để lỗi `3003` không làm chậm hay đổi cách báo `Stopped`.
     - Phân loại dừng khẩn cấp dùng `1012 (ReqEmergency)` (vì `1100` gộp `soft_emc` vào `emergency`), đọc định kỳ chậm ~1 giây/lần kể cả khi `1100` bình thường: ưu tiên `HARDWARE_ESTOP` khi `1012.emergency` hoặc `driver_emc` bật (kể cả lúc đang chốt mềm), đồng thời tự chốt nội bộ bền ra đĩa (**không** gửi `6004`), hủy nhiệm vụ đang chạy bằng `3003` và giữ vết sự kiện dừng cứng qua lần khởi động lại; sau khi nhả nút cứng, xe vẫn giữ `SOFT_ESTOP` cho tới khi `RESUME` kiểm tra sạch `1100`/`1110` (`is_stop=true`) và đọc lại `1012` mới ngay trước khi nhả chốt. Nếu đọc `1012` lỗi hoặc quá hạn thì báo `ESTOP_STATUS_UNKNOWN` và từ chối `RESUME`.

#### Danh sách điểm cần đối chiếu khi đấu nối với xe AMR SEER thật

- **Mã lỗi `ret_code`**: đối chiếu bảng mã `ret_code` thực tế trên firmware xe thật (không chỉ các mã của simulator như `40001`, `40011`) đối với lệnh điều hướng `3051`, tạm dừng/hủy `3001`/`3003`, dừng khẩn mềm `6004` và phản hồi `1100`/`1012`/`1110`.
- **Hành vi `1012` khi gửi `6004(true)` & phục hồi sau dừng cứng (`4009`)**: kiểm tra trên xe thật xem khi gửi `6004(true)` thì `1012.emergency` có bị bật thành `true` không *(nếu firmware thật gộp `soft_emc` vào `1012.emergency`, adapter sẽ tự khóa `RESUME` của chính nó nên bắt buộc phải kiểm chứng trước khi đưa ra xưởng)*; kiểm tra sau khi nhả nút dừng khẩn cấp vật lý xe có tự chạy tiếp nhiệm vụ cũ hay tự hủy/cần xác nhận hoặc xóa lỗi bằng `4009 (ClearAllErrors)` trước khi chạy tiếp. **Giới hạn kỹ thuật:** vì adapter đọc trạng thái theo chu kỳ `SEER_POLL_INTERVAL_MS` (`200 ms`), nếu một xung dừng cứng phần cứng bật rồi tắt hoàn toàn lọt gọn giữa 2 nhịp poll (`< 200 ms`) thì phần mềm polling TCP không thể bắt và bịt khoảng trống này — nhà xưởng vẫn bắt buộc có mạch an toàn dừng khẩn cấp phần cứng độc lập (`SIL/PLe`) trên xe.
- **Đồng bộ `1100` và `1110` sau `2000` và `3003`**: kiểm tra trên firmware thật xem sau `2000 (StopRobot)` và `3003 (CancelNavigation)`, cả `task_status` trong `1100` lẫn `task_status_list` trong `1110` có đồng bộ về trạng thái kết thúc (`6`/`0`) và `is_stop=true` hay bị lệch pha (có thể tái hiện kiểm thử trên simulator qua `POST /sim/api/faults/task-desync`).
- **Giới hạn số kết nối mỗi cổng**: kiểm tra số kết nối TCP đồng thời tối đa mà bộ điều khiển xe thật cho phép trên từng cổng (nhất là cổng điều hướng `19206` đang dùng 2 socket khi `SEER_PRIORITY_CONN=true`); nếu bộ điều khiển chỉ nhận 1 kết nối/cổng thì đặt `SEER_PRIORITY_CONN=false`.
- **Quyền điều khiển `4005`**: xác minh cơ chế `current_lock` khi chạy chung với Roboshop hoặc hệ điều phối khác, chỉ bật `SEER_PREEMPT_CONTROL=true` (kèm `SEER_PREEMPT_NICKNAME`) khi đã chốt quy trình vận hành để tránh giành quyền ngầm lúc đang lái tay.
- **Lỗi khi hai trạm không có đường**: thử gửi `3051` giữa hai trạm không liên thông hoặc bị khóa tuyến trên bản đồ thật để đối chiếu chính xác `ret_code`, `err_msg`, mã `task_status` (`FAILED = 5`) và dữ liệu trả về từ `1110`.

Hướng dẫn chi tiết cho dev: [docs/10-repo-structure-and-dev-guide.md](./docs/10-repo-structure-and-dev-guide.md).

---

## 6. Lộ trình

| Bước | Nội dung | Trạng thái |
| :-: | :-- | :-- |
| 1 | `pkg/adaptersdk`, `simulators/shuttle`, `internal/adapters/asrs` (S7 DB999) + `simulators/asrs-plc` | **Xong** (đã test S7 thật + E2E đa hãng) |
| 2 | Hạ tầng edge, safety supervisor, REST (`/devices`, `/events`), Ops Console 2D (PixiJS) | **Xong** |
| 3 | Spatial Engine bản đồ 3 tầng (`SiteMap` → `WarehouseMap` → `DeviceLayer`, Affine 6-DOF, `map_db` PostgreSQL, OpenAPI 3) + Map Studio 2D | **Xong** |
| 4 | Traffic Engine (SIPP, Unloop, Handover) | Thiết kế |
| 5 | Temporal + CEL | Thiết kế |
| 6 | Replay, RBAC, WMS tùy chọn, pilot xưởng | Thiết kế |

---

## 7. Tài liệu thiết kế

| # | Tài liệu | Nội dung |
| :-: | :-- | :-- |
| 01 | [Khảo sát Hetu VM](./docs/01-hetu-vm-survey-report.md) | Cây thư mục, service, schema, cấu hình thực tế |
| 02 | [Kiến trúc hệ thống](./docs/02-system-architecture.md) | Microservices, luồng realtime, Device Abstraction Layer |
| 03 | [Database schema](./docs/03-database-schema-design.md) | DDL 4 miền, Redis keyspace |
| 04 | [API / MQTT / MQ](./docs/04-api-mqtt-mq-specification.md) | REST, topic, hàng đợi |
| 05 | [Bóc tách Megvii](./docs/05-megvii-teardown-keep-vs-improve.md) | Giữ gì, cải tiến gì |
| 06 | [Blueprint & thuật toán](./docs/06-enterprise-project-blueprint-and-roadmap.md) | SIPP, Hungarian, deadlock, handshake PLC |
| 07 | [Hạ tầng & mạng](./docs/07-physical-infrastructure-and-network-plan.md) | PC lab → server vật lý |
| 08 | [Điều phối & WBS](./docs/08-phased-wbs-and-execution-plan.md) | Cơ chế điều phối Megvii, WBS 38 tuần |
| 09 | [Kiến trúc hợp nhất đa hãng](./docs/09-smart-factory-unified-architecture.md) | Phản biện sơ đồ, `.env` chuẩn, 6 bước |
| 10 | [Cấu trúc repo & hướng dẫn dev](./docs/10-repo-structure-and-dev-guide.md) | Thư mục, cách chạy, quy ước thêm phần mới |
| 11 | [Bản đồ không gian 3 tầng & hợp đồng WMS](./docs/11-three-tier-spatial-map-and-wms-contract.md) | Mô hình 3 tầng, Affine 6-DOF, khóa vùng, quy trình publish |
| 12 | [API nhiệm vụ WMS & đồng bộ tồn kho](./docs/12-wms-task-and-inventory-sync-api.md) | Hợp đồng REST/MQTT giữa WMS và Platform (để triển khai sau) |

> Các tài liệu `02`–`04` mô tả thiết kế đích; code hiện tại là tập con của chúng (topic dùng `factory/v1/...` của tài liệu 09/10).
