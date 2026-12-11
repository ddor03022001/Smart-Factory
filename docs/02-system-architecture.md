# 02. Kiến Trúc Tổng Thể Hệ Thống & Phân Lớp Device Abstraction Layer

Tài liệu này định nghĩa kiến trúc mục tiêu cho nền tảng **Điều Phối Đội Xe Tự Hành & Thiết Bị Kho Thông Minh (Next-Gen RCS / WES Platform)** — kế thừa đầy đủ kinh nghiệm thực chiến từ hệ thống Megvii Hetu đã khảo sát (đa chủng loại robot, đa tầng, liên động PLC/thang nâng/băng tải, giải deadlock, phát lại 2D), đồng thời **tách rời hoàn toàn khối monolith `tes`** thành hệ sinh thái Microservices sự kiện thời gian thực (Event-Driven Real-Time Architecture).

---

## 1. Tổng Quan Kiến Trúc Microservices

Thay vì gom toàn bộ vào 1 tiến trình `tes` như hệ thống cũ, kiến trúc mới chia hệ thống thành **5 tầng chức năng (Planes)** với ranh giới trách nhiệm và ngân sách độ trễ (latency budget) rõ ràng:

```mermaid
flowchart TB
    subgraph Clients["Tầng Giao Diện & Hệ Thống Ngoài"]
        WMS["WMS / ERP / MES"]
        EOMS["Web Console (2D/3D Live Ops)"]
        ReplayUI["Replay & Simulation Studio"]
        PDA["PDA / Mobile App"]
    end

    subgraph Edge["Tầng Biên & Bảo Mật (Edge Plane)"]
        GW["API Gateway (OpenResty / Envoy) - HTTP/WS :80/:443 & gRPC :50051"]
        IAM["Auth & IAM Service (OAuth2/JWT, RBAC, Audit)"]
        Files["File & Artifact Service (Maps .pb/.json, SLAM, OTA, Logs)"]
    end

    subgraph Core["Tầng Điều Phối Lõi (Orchestration & Control Plane)"]
        MapSvc["Map & Topology Service (Multi-Floor Graph, Versioning)"]
        OrderSvc["Order & Task Orchestrator (Task -> Step DAG, Station Handover)"]
        FleetSvc["Fleet & Dispatch Service (Global Matcher, Charging, Homing)"]
        TrafficSvc["Traffic & Routing Engine (Time-Expanded A*, Zone/Segment Lock, Unloop)"]
        PluginSvc["Plugin & Workflow Service (Customer Rules, JS/WASM Sandbox)"]
    end

    subgraph DAL["Tầng Trừu Tượng Hóa Thiết Bị (Device Abstraction Layer)"]
        DevGW["Device Gateway Cluster (Active-Active HA, Redis Lease)"]
        VDA["VDA 5050 / AMR Driver (MQTT / TLS)"]
        ShuttleDrv["4-Way Shuttle & Proprietary Driver (TCP Binary / TLS)"]
        PLCDrv["Industrial PLC Driver (S7, Modbus TCP, Mitsubishi SLMP, OPC-UA)"]
        SimDrv["Digital Twin / Virtual Device Driver"]
    end

    subgraph Infra["Tầng Hạ Tầng Dữ Liệu & Truyền Thông"]
        PG[("PostgreSQL / MySQL (Database-per-Service)")]
        Redis[("Redis Cluster (Hot State, Locks, Leases)")]
        EMQX["EMQX Broker (MQTT :1883 / WS :8083)"]
        MQ["Message Queue (NSQ / NATS JetStream)"]
        TSDB[("TimescaleDB / InfluxDB (Telemetry & Replay)")]
        ES[("OpenSearch / Elasticsearch (Execution Logs)")]
    end

    subgraph Telemetry["Tầng Quan Sát & Phát Lại"]
        TeleSvc["Telemetry, Replay & Analytics Service"]
    end

    WMS --> GW
    EOMS --> GW
    EOMS -. "WS MQTT (2D Frames)" .-> EMQX
    ReplayUI --> GW
    ReplayUI -. "WS MQTT (Replay)" .-> EMQX
    PDA --> GW

    GW --> IAM
    GW --> MapSvc
    GW --> OrderSvc
    GW --> FleetSvc
    GW --> TrafficSvc
    GW --> PluginSvc
    GW --> Files

    OrderSvc <--> MQ
    FleetSvc <--> MQ
    TrafficSvc <--> MQ
    DevGW <--> MQ
    PluginSvc <--> MQ
    TeleSvc <--> MQ

    OrderSvc -. "gRPC (Sync Route/Reserve)" .-> TrafficSvc
    FleetSvc -. "gRPC (ETA / Cost Matrix)" .-> TrafficSvc
    TrafficSvc -. "gRPC (Emergency Stop / Control)" .-> DevGW

    DevGW --> VDA
    DevGW --> ShuttleDrv
    DevGW --> PLCDrv
    DevGW --> SimDrv

    VDA <--> EMQX
    ShuttleDrv <--> EMQX

    MapSvc --> PG
    OrderSvc --> PG
    FleetSvc --> PG
    TrafficSvc --> Redis
    FleetSvc --> Redis
    DevGW --> Redis
    TeleSvc --> TSDB
    TeleSvc --> ES
```

### 1.1. Bảng Phân Tách Trách Nhiệm Các Microservices

| Microservice | Ánh Xạ Từ Hà Đồ Cũ | Ngôn Ngữ / Stack Đề Xuất | Trách Nhiệm Cốt Lõi & Ranh Giới Dữ Liệu |
| :--- | :--- | :--- | :--- |
| **`api-gateway`** | `mgks.biz.hetu.router` | Envoy hoặc OpenResty + Lua | Điểm vào duy nhất HTTP/HTTPS/WS/gRPC, cấp `Trace-Id`/`X-Request-Id`, Rate Limit (Token Bucket theo endpoint), kiểm tra JWT, CORS, định tuyến tới service nội bộ. **Không chứa logic tìm đường hay nghiệp vụ.** |
| **`auth-iam-service`** | `mgks.biz.hetu.auth` | Go / Java (Spring Security) | Quản lý tài khoản, vai trò RBAC, API Key cho WMS/ERP, OAuth2/JWT, nhật ký thao tác vận hành (`audit_logs`), phân quyền theo kho/khu vực (multi-warehouse scoping). |
| **`map-topology-service`** | Cụm `map_*` trong `tes` | Go + PostgreSQL/MySQL | Quản lý phiên bản bản đồ (`draft` → `published` → `rollback`), đồ thị đa tầng (`sub_map`, `node`, `edge`, `link`), `zone`, `station`, `traffic_segment`, `safe_area`, mã QR/landmark; đồng bộ snapshot bản đồ qua event sang `traffic-routing-engine` và push gói bản đồ xuống robot qua `file-artifact-service`. |
| **`order-task-orchestrator`** | Cụm `task`/`step`/`t_station_flow`/`messages` trong `tes` | Go + PostgreSQL/MySQL + MQ | Nhận lệnh từ WMS/WES (idempotent theo `request_id`), quản lý vòng đời Container (`pod`/`frame`), phân rã **Order/Task → Step DAG** (kể cả liên tầng: `AGV → Elevator → Shuttle` hoặc băng tải), quản lý phụ thuộc (`task_dependency`, `step_dependency`), đồng bộ bàn giao trạm (`station_handover`) và đẩy webhook callback bằng Transactional Outbox. |
| **`fleet-dispatch-service`** | Cụm `robot`/`robot_group`/GlobalDispatch trong `tes` | Go + Redis + DB | Quản lý đội xe đa chủng loại (`S-AGV`, `T-AGV`, `PalletShuttle`, `AMR`, `Forklift`), nhóm vận lực (`fleet_group`), tính toán gán xe tối ưu toàn cục (Hungarian / Min-Cost Flow mỗi 1–2 giây dựa trên ma trận chi phí từ Traffic Engine), cướp/nhường tác vụ (`preemption`), lập lịch sạc tự động (opportunistic/threshold charging) và tự động về điểm nghỉ (`homing`/`rest`). |
| **`traffic-routing-engine`** | Cụm `t_navi*`/`segment`/`safe_area` trong `tes` | Go / Rust / C++ (In-Memory Graph + Redis) | **Trái tim thời gian thực (p99 < 20ms):** Giữ toàn bộ đồ thị bản đồ trong RAM (phân vùng theo `region_id`/`map_id`), chạy thuật toán tìm đường có ràng buộc động học (Time-Expanded A* / Priority-Based Planning / CBS), cấp phát khóa **Node / Edge / Segment / Zone** theo cửa sổ thời gian (reservation window), phát hiện & giải vòng lặp kẹt xe (**Deadlock / Loop Detection & Avoidance**), thực thi **Safe-Area Emergency Stop** khi cửa an toàn mở. |
| **`device-gateway` (DAL)** | `mgks.biz.hetu.hub-connecter` | Go + Redis + EMQX + MQ | Tầng trừu tượng hóa phần cứng & chuyển đổi giao thức hai chiều. Chuyển đổi giữa **Canonical Command / Canonical Telemetry** của lõi với từng giao thức vật lý (VDA 5050 MQTT, TCP Binary, Siemens S7, Modbus TCP, Mitsubishi SLMP, OPC-UA, HTTP/REST của nhà cung cấp ngoài). Chạy cụm Active-Active với cơ chế lease kết nối qua Redis. |
| **`plugin-workflow-service`** | `mgks.biz.hetu.plugin` | Go + V8/QuickJS hoặc WASM | Chạy quy tắc tùy biến theo từng dự án kho (chiến lược chọn làn pallet, quy tắc gom/tách pallet, kịch bản stress-test & mô phỏng) mà không cần sửa code lõi; giao tiếp qua REST/gRPC & Event Bus trong sandbox có timeout/memory limit. |
| **`telemetry-replay-service`** | `telegraf` + `manage2d` + `analyse_*` trong `tes` | Go + TimescaleDB/InfluxDB + OpenSearch | Hợp nhất luồng trạng thái xe/pod/traffic ở tần suất 5–10 Hz, nén thành khung hình **Snapshot + Delta Frame** phát lên EMQX WebSocket cho màn hình 2D/3D (hỗ trợ `MonitorFocus` theo từng `sub_map_id` để tiết kiệm băng thông), ghi chuỗi thời gian phục vụ **Replay (TESPlay)** và tính toán KPI hiệu suất (tỷ lệ chạy rỗng/đầy tải, thời gian chờ thang, heatmap tắc nghẽn). |
| **`file-artifact-service`** | `mgks.biz.hetu.file-broker` | MinIO / S3-compatible + Go | Lưu trữ bản đồ `.pb`/`.json`/PNG SLAM, firmware OTA của robot, gói log trích xuất khi gặp lỗi (`device_log`), file cấu hình dự án; cấp pre-signed URL cho thiết bị tải trực tiếp. |

---

## 2. Luồng Dữ Liệu Thời Gian Thực (Real-Time Data Flows)

Hệ thống vận hành đồng thời **4 vòng lặp thời gian thực** với yêu cầu độ tin cậy và độ trễ khác biệt:

### 2.1. Vòng Lặp 1: Điều Phối Nhiệm Vụ, Khóa Giao Thông & Thực Thi Lệnh (Command & Traffic Loop)

Đây là luồng quan trọng nhất đảm bảo **không bao giờ xảy ra va chạm** và **lệnh thực thi đúng thứ tự (exactly-once effect)**:

```mermaid
sequenceDiagram
    autonumber
    participant WMS as WMS / WES
    participant Orch as Order & Task Orchestrator
    participant Fleet as Fleet & Dispatch Service
    participant Traffic as Traffic & Routing Engine
    participant MQ as Message Queue (NSQ/NATS)
    participant GW as Device Gateway (DAL)
    participant Robot as Autonomous Robot (AGV/Shuttle)

    WMS->>Orch: POST /api/v1/tasks (request_id, pod_id, dst_station)
    Orch->>Orch: Idempotency check + Tạo Task & Step DAG (DB)
    Orch->>MQ: Publish `task.step.ready` (step_id, src, dst, constraints)

    MQ->>Fleet: Consume `task.step.ready`
    Fleet->>Traffic: gRPC BatchEstimateCost(candidate_robots, src, dst)
    Traffic-->>Fleet: Cost matrix + ETA + reachability
    Fleet->>Fleet: Global Matching & Acquire Robot Lock (Redis + DB)
    Fleet->>MQ: Publish `dispatch.step.assigned` (step_id, robot_id)

    MQ->>Traffic: Consume `dispatch.step.assigned`
    Traffic->>Traffic: Time-Expanded Pathfinding + Lock Node/Edge/Segment Window
    Traffic->>MQ: Publish `device.command.dispatch` (cmd_id, seq, horizon_nodes, actions)

    MQ->>GW: Consume `device.command.dispatch` (partitioned by robot_id)
    GW->>GW: Map Canonical Command -> VDA 5050 / Proprietary / PLC Frame
    GW->>Robot: MQTT QoS 1/2 hoặc TCP Frame (orderId, orderUpdateId, nodes/edges)
    Robot-->>GW: ACK (cmd_id, accepted)
    GW->>MQ: Publish `device.command.feedback` (ACK)

    loop Mỗi 100ms - 200ms (5-10 Hz)
        Robot-->>GW: State Report (x, y, theta, current_node, battery, load_state, errors)
        GW->>MQ: Publish `device.telemetry.state` (key=robot_id)
        MQ->>Traffic: Cập nhật vị trí -> Giải phóng khóa node đã đi qua -> Cấp thêm horizon mới
        Traffic->>MQ: Publish `device.command.dispatch` (stitching next nodes)
    end

    Robot-->>GW: Action Finished (UNLOAD_POD / REACHED_GOAL)
    GW->>MQ: Publish `device.command.feedback` (COMPLETED)
    MQ->>Orch: Hoàn tất Step -> Mở khóa Step kế tiếp / Hoàn tất Task -> Outbox Webhook WMS
```

**Ngân sách độ trễ thiết kế (End-to-End Latency Budget):**
- **Telemetry Ingestion (`Robot → GW → Traffic Engine`):** `< 50 ms` p99 (sử dụng kết nối persistent MQTT/TCP + xử lý in-memory).
- **Pathfinding & Reservation Extension (`Traffic Engine`):** `< 20 ms` cho đồ thị 5.000 node (incremental reservation horizon 3–6 node phía trước robot).
- **Safe-Area Emergency Stop (`PLC SafeDoor → GW → Traffic Engine → All Robots in Zone`):** `< 100 ms` qua đường ưu tiên cao (gRPC direct + MQTT QoS 1/2 bypass hàng đợi thường).

### 2.2. Vòng Lặp 2: Bàn Giao Liên Tầng & Liên Động Thiết Bị Phụ Trợ (Cross-Floor Elevator / Conveyor Handover)

Kế thừa cơ chế `t_station_flow` và thanh ghi `megviiElevator` từ khảo sát thực tế, một Task vận chuyển pallet từ Tầng 1 lên Tầng 3 bằng 4-Way Pallet Shuttle (hoặc AGV ↔ Thang nâng ↔ Shuttle) được **Order & Task Orchestrator** tự động phân rã thành **Step DAG có đồng bộ tín hiệu bắt tay (Handshake State Machine)**:

```mermaid
stateDiagram-v2
    [*] --> STEP1_PICK_TO_ENTRY: "Step 1: Robot tầng 1 mang Pallet tới điểm chờ trước thang (Entry Buffer)"
    STEP1_PICK_TO_ENTRY --> STEP2_CALL_ELEVATOR: "Step 2: Gọi Thang nâng về Tầng 1 (PLC WorkType=MOVE_TO_L1)"
    STEP2_CALL_ELEVATOR --> HANDSHAKE_IN: "Thang báo Ready & Guard Open & NoCargo (PLC Register 12299/12308)"
    HANDSHAKE_IN --> STEP3_LOAD_ELEVATOR: "Step 3: Robot đi vào thang (hoặc băng tải đẩy Pallet vào) & nhả hàng"
    STEP3_LOAD_ELEVATOR --> STEP4_ELEVATOR_MOVE: "Robot thoát khỏi vùng an toàn thang -> Lệnh thang chạy lên Tầng 3"
    STEP4_ELEVATOR_MOVE --> HANDSHAKE_OUT: "Thang tới Tầng 3 & InteractiveStatus=READY_UNLOAD"
    HANDSHAKE_OUT --> STEP5_PICK_FROM_EXIT: "Step 5: Robot tầng 3 nhận Pallet tại cổng thang -> đưa về ô kệ lưu trữ (Storage Slot)"
    STEP5_PICK_FROM_EXIT --> [*]: "Hoàn tất Task & Giải phóng khóa thang"
```

> **Nguyên tắc an toàn bắt buộc khi liên động PLC:**
> - **Dual-Source Verification (Xác thực kép):** Trước khi cấp lệnh cho robot tiến vào cabin thang nâng (`STEP3`), `Traffic Engine` bắt buộc kiểm tra đồng thời: (1) `current_layer == target_layer`, (2) `elevator_system_status == STANDBY/READY`, (3) `guard_door_status == OPEN`, (4) `have_cargo == FALSE` (với chế độ chuyển pallet) và (5) `PLC LifeCounter` còn nhảy nhịp trong cửa sổ `< 2 giây`.
> - **Keep-Alive Heartbeat (Watchdog):** `Device Gateway` ghi `WCSLifeCounter` định kỳ 1 giây xuống PLC (như thanh ghi `12369` trong `hub-connecter-init.sql`); nếu mất kết nối, PLC tự chuyển về trạng thái an toàn (Safe Stop).

### 2.3. Vòng Lặp 3: Luồng Giám Sát 2D Thời Gian Thực & Phát Lại (Live Monitor & Replay Loop)

Kế thừa cơ chế thông minh từ log thực tế của Hà Đồ (`POST /apiv2/triggerPush`, `POST /apiv2/setMonitorFocus`, MQTT `/monitor/frame` & `/monitor/abnormal`), đồng thời loại bỏ nhược điểm ghi/tail file đĩa của `telegraf`:

1. **Stream Ingestion:** `device-gateway` và `traffic-routing-engine` xuất các sự kiện vị trí, trạng thái pod, đoạn đường đang giữ khóa (`reserve`/`plan`), và cảnh báo lên kênh MQ `device.telemetry.state` và `alarm.lifecycle.events`.
2. **Frame Aggregator (`telemetry-replay-service`):**
   - Mỗi **200 ms (5 FPS)** tổng hợp 1 khung hình **Delta Frame** (chỉ chứa các robot/pod/node có thay đổi so với frame trước) và đẩy lên EMQX topic `rcs/v1/monitor/{region_id}/submap/{sub_map_id}/delta` (QoS 0).
   - Khi trình duyệt mới kết nối hoặc đổi tầng/khu vực, UI gọi `POST /api/v1/monitor/focus` → dịch vụ gửi ngay 1 **Full Snapshot Frame** tới topic riêng của client `rcs/v1/monitor/client/{client_id}/snapshot` (QoS 1).
   - Song song, ghi nén theo lô (mỗi 1–5 giây) vào **TimescaleDB / InfluxDB** để màn hình **Replay Studio** tua lại toàn bộ diễn biến kho tại bất kỳ mốc thời gian nào (hỗ trợ tốc độ `0.5x` đến `16x`).

### 2.4. Vòng Lặp 4: Phát Hiện & Giải Quyết Kẹt Xe (Deadlock Detection & Unlooping)

Kế thừa thiết kế `t_navi_loop` và `t_navi_avoid` của Hà Đồ:
- `traffic-routing-engine` duy trì **Wait-For Graph (Đồ thị chờ tài nguyên)** trong bộ nhớ: cạnh có hướng $R_A \to R_B$ tồn tại nếu nút tiếp theo trong lộ trình của $R_A$ đang bị $R_B$ giữ khóa.
- Mỗi 500 ms (hoặc ngay khi xảy ra trạng thái `BLOCKED`), bộ phát hiện chạy **Tarjan's Strongly Connected Components / Cycle Detection** trên Wait-For Graph:
  - **Tắc 1 chiều (Blocking by Idle Robot):** Nếu $R_B$ đang rảnh (`IDLE`) chắn đường $R_A$, phát sinh ngay lệnh **Advance Avoidance** đẩy $R_B$ tới nút tránh gần nhất có `allow_avoid = true`.
  - **Vòng lặp kẹt xe (Cyclic Deadlock $R_A \to R_B \to \dots \to R_A$):** Tạo bản ghi `deadlock_loop`, chọn robot có chi phí giải phóng thấp nhất (ưu tiên xe không tải hoặc gần nút rẽ nhánh/nút tránh nhất), cấp **Avoidance Plan** tạm thời để phá vỡ chu trình, sau khi xe khác đi qua sẽ tự động khôi phục (`auto_resume = true`) lộ trình gốc.

---

## 3. Phân Lớp Device Abstraction Layer (DAL — `device-gateway`)

Đây là lớp kiến trúc quyết định khả năng mở rộng đa hãng (multi-vendor) của dự án mới, phát triển trực tiếp từ mô hình `hub-connecter` đã khảo sát.

### 3.1. Kiến Trúc Nội Bộ 4 Lớp Của Device Gateway

```mermaid
flowchart LR
    subgraph CoreSide["Giao Diện Lõi (Northbound)"]
        MQIn["MQ Consumer (device.command.dispatch)"]
        GRPCIn["gRPC Server (Sync Control / PLC Read / E-Stop)"]
        MQOut["MQ Producer (device.telemetry.state / feedback)"]
    end

    subgraph DALCore["Lõi Chuẩn Hóa (Canonical Engine)"]
        Router["Command Router & Session Registry"]
        Lease["HA Lease Manager (Redis Heartbeat 1s / TTL 3s)"]
        Model["Canonical Device Model (AMR / Shuttle / Elevator / Conveyor / Door)"]
        Norm["State Normalizer & Error Code Mapper"]
        Plugin["Driver Plugin Sandbox (JS / WASM Hook)"]
    end

    subgraph Drivers["Tầng Protocol Drivers (Southbound)"]
        D1["VDA 5050 Driver (MQTT v5 + TLS)"]
        D2["Proprietary AGV/Shuttle (TCP Binary :40002 / TLS :40802)"]
        D3["Siemens S7 Driver (ISO-on-TCP :102, DB Blocks)"]
        D4["Modbus TCP Driver (:502, Holding/Coil Registers)"]
        D5["Mitsubishi SLMP / MC (TCP Binary/ASCII)"]
        D6["OPC-UA & HTTP Adapter (Vendor WCS / Robot Arm / RFID)"]
        D7["Built-in Simulator Driver (Virtual Fleet & PLC)"]
    end

    MQIn --> Router
    GRPCIn --> Router
    Router <--> Lease
    Router --> Model
    Model --> Plugin
    Plugin --> D1
    Plugin --> D2
    Plugin --> D3
    Plugin --> D4
    Plugin --> D5
    Plugin --> D6
    Plugin --> D7

    D1 --> Norm
    D2 --> Norm
    D3 --> Norm
    D4 --> Norm
    D5 --> Norm
    D6 --> Norm
    D7 --> Norm
    Norm --> MQOut
```

### 3.2. Thiết Kế Interface Chuẩn Hóa (Canonical Driver Contracts)

Mọi thiết bị vật lý thuộc bất kỳ hãng nào đều được trừu tượng hóa về **2 nhóm năng lực chuẩn (Capability Interfaces)** để các dịch vụ lõi (`Orchestrator`, `Fleet`, `Traffic`) không bao giờ phải viết `if/else` theo hãng thiết bị:

1. **`MobileRobotDriver` (dành cho `S-AGV`, `T-AGV`, `PalletShuttle`, `Forklift-AMR`, `SpeedyShuttle`):**
   - `SendNavigationOrder(order_id, update_id, nodes[], edges[])` — Gửi lộ trình tăng dần (stitching) kèm thông số vận tốc, góc quay, độ chính xác dừng, đường thẳng/Bezier.
   - `SendInstantAction(action_type, params)` — Lệnh tức thì: `STOP_PAUSE`, `EMERGENCY_STOP`, `RESUME`, `CANCEL_ORDER`, `LIFT_UP`, `LIFT_DOWN`, `ROTATE_POD`, `START_CHARGE`, `STOP_CHARGE`, `CHANGE_SUBMAP`, `EXTRACT_LOG`, `UPDATE_MAP`.
   - `OnStateReport(CanonicalRobotState)` — Chuẩn hóa tọa độ $(x, y, z, \theta)$, `current_node_id`, `battery_soc`, `load_state` (có/không container + `pod_barcode`), `operating_mode` (`AUTOMATIC`/`MANUAL`/`TEACH`/`RESCUE`), `safety_state` (`E_STOP`, `FIELD_VIOLATED`), `errors[]`.

2. **`StationaryEquipmentDriver` (dành cho `Elevator`, `PalletLine`, `FolderPallet`, `AutoDoor`, `SafeDoor`, `Photoelectric`, `ThreeColorLight`, `RobotArm`, `RFID`):**
   - `ExecuteWorkOrder(work_id, work_type, from_port, from_layer, to_port, to_layer)` — Dùng cho thang nâng, băng tải phân loại, máy xếp/dỡ pallet, cánh tay robot.
   - `SetSignal(signal_name, value)` — Dùng cho cửa tự động (mở/đóng), đèn 3 màu Andon (xanh/vàng/đỏ/còi), tín hiệu cho phép ra/vào băng tải.
   - `ReadEquipmentState()` / `OnSignalChange(CanonicalEquipmentState)` — Chuẩn hóa thanh ghi PLC (S7 DB block, Modbus Register, SLMP Word/Bit) thành thuộc tính ngữ nghĩa rõ ràng (`current_layer`, `have_cargo`, `have_vehicle`, `door_interlock_state`, `interactive_status`, `alarm_codes[]`) dựa trên bảng ánh xạ `plc_register_mappings` trong DB thay vì hardcode trong mã nguồn.

### 3.3. Cơ Chế High Availability (HA) & Connection Ownership

Kế thừa trực tiếp cơ chế đã chứng minh hiệu quả từ `hub-connecter`:
- **Phân loại kết nối (`connect_mode`):**
  - `SERVER` (`connect_type = 0`): Thiết bị chủ động kết nối vào Gateway (AGV/AMR qua EMQX hoặc TCP Load Balancer `:40002`). Mọi instance Gateway đều có thể nhận, trạng thái phiên lưu trên Redis (`dal:session:{device_sn} -> gateway_instance_id`).
  - `CLIENT` (`connect_type = 1`): Gateway chủ động kết nối tới thiết bị (PLC S7/Modbus/SLMP, Thang nâng, Băng tải). Để tránh 2 instance Gateway cùng ghi vào 1 PLC, mỗi thiết bị `CLIENT` được gán **Distributed Lease** trong Redis (`SET dal:lease:{device_sn} {instance_id} NX EX 5`).
- **Tự động chuyển đổi dự phòng (Auto-Failover < 5 giây):**
  - Mỗi instance `device-gateway` gia hạn heartbeat `dal:gateway:alive:{instance_id}` mỗi 1 giây (TTL 3 giây).
  - Nếu 1 instance gặp sự cố, các instance còn lại phát hiện qua vòng quét `ReconcileOrphanDevices` (mỗi 2–3 giây), chiếm lease hợp lệ và tự động tái thiết lập kết nối TCP/PLC mà không cần khởi động lại cụm.
- **Chế độ Simulation (Digital Twin) tích hợp sẵn:**
  - Mỗi thiết bị trong DB có cờ `execution_mode = REAL | SIMULATOR`. Khi đặt `SIMULATOR`, Gateway tự định tuyến sang `SimDrv` (mô phỏng vật lý tốc độ, gia tốc, thời gian xoay/nâng/hạ, tiêu hao pin, chu kỳ nâng thang nâng) để test toàn bộ luồng thật từ WMS → Orchestrator → Traffic → UI 2D mà không cần thiết bị thật.

---

## 4. Kiến Trúc Triển Khai, Bảo Mật & Khả Năng Quan Sát

### 4.1. Triển Khai (Deployment Topology)
- **Môi trường kho đơn nút / Edge Server (tương đương máy ảo hiện tại):** Docker Compose / Single-node K3s với phân bổ tài nguyên cố định (CPU/RAM limits), sử dụng `depends_on` + healthcheck có thứ tự rõ ràng:
  1. **Tier 0 (Infra):** PostgreSQL/MySQL, Redis, EMQX, NSQ/NATS, TimescaleDB/InfluxDB, OpenSearch, MinIO.
  2. **Tier 1 (Edge & Foundation):** `api-gateway`, `auth-iam-service`, `file-artifact-service`, `map-topology-service`.
  3. **Tier 2 (DAL & Telemetry):** `device-gateway`, `telemetry-replay-service`, `plugin-workflow-service`.
  4. **Tier 3 (Real-Time Control):** `traffic-routing-engine`, `fleet-dispatch-service`, `order-task-orchestrator`.
  5. **Tier 4 (Web Frontends):** `web-ops-console`, `web-replay-studio`.
- **Môi trường kho lớn / Yêu cầu HA 99.95%:** Cụm 3 node Kubernetes (Active-Standby cho `traffic-routing-engine` sử dụng Raft/Redis Leader Election để đảm bảo duy nhất 1 Leader giữ khóa giao thông mỗi `region_id`; Active-Active ngang cho `api-gateway`, `order-task-orchestrator`, `device-gateway`, `telemetry-replay-service`).

### 4.2. Bảo Mật & Vận Hành An Toàn
- **Phân tách mạng OT/IT:** Mạng thiết bị/PLC (`OT VLAN`) chỉ được phép giao tiếp tới `device-gateway` và `EMQX`; cấm truy cập trực tiếp từ mạng OT vào Database hay WMS.
- **Không lưu cứng mật khẩu:** Toàn bộ thông tin đăng nhập DB/Redis/EMQX/PLC tiêm qua Secret Manager (K8s Secrets / HashiCorp Vault), mã hóa TLS 1.3 giữa Gateway và Robot/UI.
- **Giám sát (Observability) chuẩn hóa theo kinh nghiệm từ Grafana Dashboard của Hà Đồ:**
  - Thu thập đầy đủ bộ Golden Metrics qua OpenTelemetry / Prometheus: `rcs_pathfind_duration_seconds`, `rcs_global_dispatch_duration_seconds`, `rcs_deadlock_loops_total`, `rcs_traffic_lock_wait_seconds`, `dal_device_command_latency_seconds`, `dal_plc_poll_errors_total`, `mqtt_messages_published_total`.
  - Truyền xuyên suốt `trace_id` (W3C Trace Context) từ HTTP request của WMS → Task → Step → Command → MQ → Device Gateway → Robot/PLC log để truy vết 100% sự cố trong vài giây.
