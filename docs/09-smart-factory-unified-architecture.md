# 09. Kiến Trúc Tổng Thể Nền Tảng Điều Khiển Nhà Máy Thông Minh Đa Hãng (Unified Smart Factory Architecture)

Tài liệu này phản biện, hoàn thiện và hợp nhất **Sơ đồ Kiến trúc Smart Factory đa hãng** của bạn với **kinh nghiệm công nghiệp thực chiến đã bóc tách từ Megvii Hetu (`docs/01`–`08`)** và thực tế triển khai module **`Gateway-PLC-WMS` (`asrs-gateway-crane1`)** bạn đang phát triển — chỉ rõ **cái nào giữ chặt, cái nào bắt buộc bổ sung, cái nào nên bỏ/hoãn** và **thứ tự xây dựng từng phần (Incremental Build Order)** để bắt tay làm ngay trên PC công ty.

---

## 1. Đánh Giá Phản Biện Sơ Đồ Kiến Trúc Của Bạn

### 1.1. 5 Điểm Rất Xuất Sắc — Phải Giữ Chặt
1. **Quy đổi tọa độ Affine trong `Spatial Engine`:** Ý tưởng cực kỳ sắc bén cho nhà máy đa hãng — mỗi hãng AMR/AGV/Shuttle/ASRS có gốc tọa độ $(0,0)$ và chiều trục khác nhau; ma trận Affine $3 \times 3$ chuẩn hóa toàn bộ về **1 Hệ Tọa Độ Nhà Máy Thống Nhất (Factory World Frame)** để hiển thị Digital Twin và chống va chạm xuyên hãng.
2. **Tách `Module WMS Đa kho` thành module cắm thêm tùy chọn:** Tránh dính chặt nghiệp vụ ERP/kế toán vào tầng điều khiển thời gian thực (đúng chuẩn công nghiệp).
3. **`Google CEL / Expr` cho Rule & Ontology:** Nhẹ (thực thi micro-giây trong Go), an toàn (không vòng lặp vô hạn), vượt trội hoàn toàn so với container JS plugin rời của Megvii trong việc khớp *Handling Unit* với *Nhãn năng lực thiết bị (Capability Tags)*.
4. **`Temporal (Go SDK)` cho Macro Workflow nối chuỗi liên hãng:** Giải quyết bài toán cực khó là chuỗi dài liên thiết bị (*AS/RS Crane xuất hàng → Băng tải → Cửa cuốn → AGV hãng A → Robot Arm hãng B*) có tạm dừng, bù trừ lỗi (Saga) và chịu crash server.
5. **Tầng `Go Adapter SDK` tích hợp sẵn Simulator bằng Goroutines:** Gọn nhẹ, chạy mượt ngay trên PC công ty (`Xeon W-1350 / 32 GB RAM`) và ôm trọn được module `Gateway-PLC-WMS` bạn đang làm.

---

### 1.2. 6 Mảnh Ghép Sống Còn Còn Thiếu — BẮT BUỘC Bổ Sung (Bài Học Từ Megvii & Xưởng Thật)

| # | Thành Phần Còn Thiếu | Lý Do Bắt Buộc Phải Có (Rủi Ro Nếu Thiếu) | Vị Trí Đặt Trong Kiến Trúc |
| :-: | :--- | :--- | :--- |
| **1** | **Tách riêng `Real-Time Fleet & Traffic Engine` (`< 20 ms`) khỏi `Temporal`** | **Bẫy kiến trúc lớn nhất:** `Temporal` ghi lịch sử sự kiện xuống DB nên chỉ dùng cho **Macro Workflow** (giây–phút). Nếu đưa vòng lặp di chuyển, khóa ngã tư, tìm đường `SIPP`, `PreApplyCmd` (gửi lệnh nối tiếp) và `Deadlock Unloop` vào Temporal sẽ gây trễ hàng trăm ms và sập DB! | Tầng 2 (chạy song song với `Temporal`, chuyên trách *Micro-Control Real-Time* trong RAM + Redis Lua). |
| **2** | **`Safety & Interlock Supervisor` (Fast-Path Bypass `< 100 ms`)** | Trong ảnh, `Cửa cuốn / Thang máy / PLC` chỉ là 1 plugin ngang hàng ở tầng dưới. Thực tế nhà máy cần 1 bộ điều phối an toàn độc lập **đi đường tắt (bypass Temporal & hàng đợi thường)**: khi cửa an toàn (`SafeDoor`) mở hoặc có `E-Stop`, lập tức dừng đồng bộ toàn bộ xe/cầu trục/thang nâng trong vùng và đếm đủ `stopped == total`. | Lớp ưu tiên cao nhất trong Tầng 2, nối thẳng gRPC xuống Tầng 3 (`Adapters`). |
| **3** | **`Fleet Energy, Exception & Rescue Manager`** | Học từ Megvii (`CheckLiftDownPod`, `abnormal`, `rescue_mode`): quản lý sạc pin 3 ngưỡng (tự hạ pallet an toàn khi tụt pin), gom & chuẩn hóa mã lỗi đa hãng về **1 bảng mã sự cố thống nhất**, hỗ trợ chế độ cứu hộ xe hỏng và đối soát sai lệch vị trí hàng hóa (*State Reconciliation*). | Tầng 2 (cạnh `Fleet & Traffic Engine`). |
| **4** | **`Device Registry, HA Lease & Artifact Store (MinIO)`** | Cần kho lưu file bản đồ `.dxf`/`.json`/SLAM, firmware OTA, log thiết bị trích xuất; và cơ chế **Redis Distributed Lease** (kế thừa `hub-connecter`) để bảo đảm tại mọi thời điểm chỉ có **duy nhất 1 Adapter instance** được phép ghi vào 1 PLC vật lý (tránh xung đột ghi DB block!). | Tầng Lưu trữ & Tầng 3 (`Go Adapter SDK`). |
| **5** | **`Replay Engine` & `Observability Stack` (Loki + Prometheus + OpenTelemetry)** | Có `TimescaleDB` nhưng chưa thấy dịch vụ phát lại lịch sử (`0.5x–16x` như TESPlay) và đo bản đồ nhiệt Wi-Fi theo tọa độ (`network_check`). Khi 2 hãng thiết bị đổ lỗi cho nhau ngoài xưởng lúc 2h sáng, **Replay + `Trace-Id` xuyên suốt** là bằng chứng duy nhất giải quyết tranh chấp. | Tầng 2 (`Telemetry & Replay Service`) + Lớp xuyên suốt. |
| **6** | **Phân ranh giới cứng `Edge LAN Xưởng` vs `Central` (Offline Survivability)** | Ảnh ghi chung `"Triển khai Edge LAN xưởng / Central"`. Bắt buộc khẳng định: toàn bộ vòng lặp điều khiển, khóa giao thông, Safety, Adapter và DB/Redis/NATS/MQTT cục bộ **chạy 100% tại Edge LAN xưởng** — đứt mạng lên Central xưởng vẫn chạy 24/7 không gián đoạn! | Mô hình triển khai Edge-First, đồng bộ bất đồng bộ lên Central. |

---

### 1.3. 5 Thứ Nên BỎ BỚT Hoặc TẠM HOÃN Để Không Bị Quá Tải (Avoid Over-Engineering)

| # | Điểm Trong Sơ Đồ Cũ | Vấn Đề Kỹ Thuật Thực Tế | Đề Xuất Tinh Gọn Thay Thế |
| :-: | :--- | :--- | :--- |
| **1** | **Go Plugin "cắm nóng" dạng `.so` (nếu định dùng stdlib `plugin`)** | **Cảnh báo:** Go `plugin` (`.so`) **không chạy trên Windows** (PC công ty bạn), cực dễ crash trên Linux khi lệch nhẹ bản Go/thư viện, và không giải phóng RAM khi unload. | Đổi sang **Out-of-Process Adapters** dùng chung **`Go Adapter SDK`**: mỗi hãng/nhóm thiết bị chạy thành **1 tiến trình/container độc lập** nối với Core qua **gRPC + NATS/MQTT** (như chính `asrs-gateway-crane1` của bạn!). Cắm/rút nóng thật sự 100%, lỗi hãng A không làm sập hãng B! |
| **2** | **`Konva` + `Three.js` 3D cho cả Map Editor & Live UI ngay từ đầu** | `Konva` (Canvas 2D không tối ưu WebGL batching) sẽ giật khi vẽ 5.000+ nút; làm `Map Editor 3D` bằng `Three.js` tốn gấp 3–4× nhân lực frontend. | Dùng **PixiJS (WebGL 2D đa tầng 60 FPS)** cho toàn bộ **Ops Console + Map Editor + Replay** trước; **`Three.js` chỉ dùng làm 3D Showcase Viewer (chỉ đọc)** ở giai đoạn sau. |
| **3** | **`PostGIS` cho bản đồ kho trong nhà** | Bản đồ xưởng/kho dùng tọa độ Descartes `(x_mm, y_mm, z_floor)` và xử lý tìm đường trong RAM; cài thêm `PostGIS` gây nặng container mà ít khai thác hết. | Dùng **`PostgreSQL 16 + JSONB` + `TimescaleDB`** cho kho trong nhà; chỉ bật `PostGIS` nếu mở rộng ra sân bãi ngoài trời dùng GPS (WGS84). |
| **4** | **`Workflow Builder (Kéo-thả No-Code UI)` ở Phase 1–2** | Xây trình kéo-thả No-Code sinh Temporal workflow rất nặng và dễ lỗi biên; giai đoạn đầu chỉ cần 5–10 kịch bản kho chuẩn. | Dùng **YAML/JSON Workflow Templates + `Google CEL` Rules** trước; chỉ xây UI kéo-thả khi đã vận hành ổn định tại nhiều xưởng. |
| **5** | **`Module WMS Đa kho` (Dồn kho ABC, FEFO, duyệt phiếu) làm cùng lúc với lõi** | Dễ làm loãng nguồn lực, mất tập trung khỏi bài toán cốt lõi là điều khiển thiết bị không va chạm & không rớt lệnh PLC. | Giai đoạn 1–2 chỉ làm **`Handling Unit Registry`** (theo dõi ID & vị trí vật lý pallet/thùng) + Mock WMS; phát triển/cắm `Module WMS` ở giai đoạn cuối. |

---

## 2. Sơ Đồ Kiến Trúc Tổng Thể Hợp Nhất (Target Multi-Vendor Smart Factory)

```mermaid
flowchart TB
    subgraph Cross["Lop Xuyen Suot: Zone-Scoped RBAC | API Gateway (JWT) | Audit Log | OpenTelemetry Trace-Id | Prometheus/Loki"]
        GW["API Gateway (Traefik / Envoy) - HTTP/WS & gRPC"]
    end

    subgraph L1["Tang 1: Ung Dung & Giao Dien (React + TypeScript + PixiJS WebGL 2D / Three.js 3D Viewer)"]
        OpsUI["Ops Console & Map Studio 2D (PixiJS) - Manual/Step, Alarm, Digital Twin"]
        ReplayUI["Replay Studio (0.5x-16x) & Wi-Fi Heatmap"]
        WMSOpt["Module WMS Da Kho (Tuy chon / Cam them - hoac noi ERP/WMS san co)"]
    end

    subgraph L2["Tang 2: LOI DIEU PHOI EDGE LAN XUONG (Go 1.23+ - Chay 100% Offline-Capable)"]
        subgraph Macro["Macro Plane (Giay - Phut)"]
            WF["Workflow Engine (Temporal Go SDK / DAG) - Noi chuoi lien hang, Saga Retry"]
            Rule["Rule & Ontology (Google CEL) - Handling Unit, Capability Match, Deep-Lane Shuffle"]
        end

        subgraph Micro["Micro Real-Time Plane (< 20 ms - In-Memory)"]
            Spatial["Spatial Engine 2D/3D - Graph, Affine Transform, Base/Horizon Lock"]
            Traffic["Fleet & Traffic Engine - SIPP, Hungarian Matcher, PreApplyCmd, Unloop, Dual-Cycle"]
            Safety["Safety & Interlock Supervisor - SafeArea E-Stop (< 100ms Fast-Path Bypass)"]
            FleetOps["Energy, Alarm & Rescue Manager - Pin 3 nguong, CheckLiftDownPod, Rescue"]
        end

        subgraph BusData["Event Bus & Storage (Edge Server)"]
            Bus["Canonical Event Bus: NATS JetStream (Internal) + EMQX MQTT (Device & 2D WS)"]
            PG[("PostgreSQL 16 + TimescaleDB (Map, HU, Orders, Telemetry, Replay)")]
            Redis[("Redis 7 (Hot Locks, Positions, Adapter PLC Leases)")]
            MinIO[("MinIO (Map .dxf/.json, Firmware, Device Logs)")]
        end

        Tele["Telemetry, Replay & Analytics Service"]
    end

    subgraph L3["Tang 3: Go Adapter SDK - Out-of-Process Adapters (gRPC / NATS / MQTT + Goroutine Simulator)"]
        A_FMS["Adapter FMS (AMR / AGV / Forklift) - VDA 5050 / REST / WS"]
        A_WCS["Adapter WCS (4-Way Shuttle / ASRS Gantry) - Gateway-PLC-WMS / TCP :40002 / S7"]
        A_Mach["Adapter Tram & May (Robot Arm / Conveyor) - OPC-UA / Modbus / S7 / SLMP"]
        A_Safe["Adapter Ha Tang & An Toan (Thang nang / Cua cuon / SafeDoor) - PLC 4-Way Handshake"]
    end

    OpsUI --> GW
    OpsUI -. "WS MQTT (Delta 2D)" .-> Bus
    ReplayUI --> GW
    WMSOpt --> GW

    GW --> WF
    GW --> Spatial
    GW --> FleetOps
    GW --> Tele

    WF <--> Rule
    WF <--> Bus
    Traffic <--> Spatial
    Traffic <--> Bus
    Safety -. "Fast-Path gRPC E-Stop" .-> A_FMS
    Safety -. "Fast-Path gRPC E-Stop" .-> A_WCS
    Safety -. "Fast-Path gRPC E-Stop" .-> A_Mach
    Safety -. "Fast-Path gRPC E-Stop" .-> A_Safe

    WF --> PG
    Spatial --> PG
    Spatial --> Redis
    Traffic --> Redis
    Tele --> PG
    Tele <--> Bus

    Bus <--> A_FMS
    Bus <--> A_WCS
    Bus <--> A_Mach
    Bus <--> A_Safe
```

---

## 3. Rà Soát & Chuẩn Hóa Module `Gateway-PLC-WMS` Hiện Có Của Bạn Vào Tầng 3

Module `Gateway-PLC-WMS` (`asrs-gateway-crane1` / `GANTRY_001`) bạn đang chạy nằm chính xác ở hộp **`Adapter WCS (AS/RS Gantry / Crane)`** thuộc Tầng 3. Dưới đây là chuẩn hóa cho file `gateway/.env` để kết nối mượt vào kiến trúc tổng thể:

```dotenv
# === 1. Định danh thiết bị theo cấu trúc đa xưởng / Zone-Scoped RBAC ===
SITE_ID=CHU_LAI_01
ZONE_ID=ZONE_ASRS_A
DEVICE_CLASS=ASRS_CRANE
DEVICE_ID=GANTRY_001
EXECUTION_MODE=SIMULATOR          # SIMULATOR (local 127.0.0.1:1102) | REAL (PLC thật cổng 102)

# === 2. Kết nối PLC Siemens S7 (tách nhịp poll an toàn cho PLC thật) ===
PLC_HOST=127.0.0.1                # Production: IP tĩnh thuộc VLAN 30 OT-PLC (VD 192.168.30.10)
PLC_PORT=1102                     # Production S7 thật: 102
PLC_RACK=0
PLC_SLOT=1
PLC_DB_NUMBER=999
PLC_POLL_INTERVAL_MS=200          # Khuyến nghị 200-500ms với PLC S7 thật (50ms chỉ dùng cho Sim local!)
PLC_READ_TIMEOUT_MS=1000
PLC_RECONNECT_INTERVAL_MS=3000
PLC_HEARTBEAT_INTERVAL_MS=1000    # Ghi LifeCounter Watchdog mỗi 1s xuống PLC

# === 3. Kết nối Canonical Event Bus (EMQX MQTT) ===
MQTT_PROTOCOL=tcp                 # Production: tls (cổng 8883)
MQTT_HOST=10.14.80.131
MQTT_PORT=1883
MQTT_USERNAME=tcs
MQTT_PASSWORD=__SET_VIA_SECRET__  # Không commit mật khẩu tĩnh vào Git
MQTT_CLIENT_ID=adapter-asrs-gantry-001
MQTT_KEEPALIVE_SEC=15
MQTT_QOS=1
MQTT_LWT_ENABLED=true             # Tự phát OFFLINE nếu gateway rớt đột ngột
MQTT_TLS_ENABLED=false            # Production: true
MQTT_TLS_SKIP_VERIFY=false
MQTT_TOPIC_PREFIX=factory/v1/CHU_LAI_01/ZONE_ASRS_A/asrs/GANTRY_001

# === 4. Vận hành, Quan sát & Lưu trạng thái ===
GATEWAY_HTTP_PORT=10170           # Mở /healthz và /metrics cho Prometheus
GATEWAY_CONFIG_DIR=./config
GATEWAY_STATE_FILE=./data/gateway_state.json # Ghi atomic (temp+rename), nâng cấp lên Redis khi chạy HA
LOG_LEVEL=info
```

---

## 4. Lộ Trình "Bắt Đầu Làm Từng Phần" (6 Bước Xây Từng Viên Gạch Trên PC Công Ty)

Để bạn có thể **tự mình hoặc cùng nhóm 2–3 người code ra kết quả chạy thật ngay sau mỗi 2–4 tuần** (không rơi vào cảnh xây nửa năm chưa thấy thiết bị chạy), hãy triển khai tuần tự theo 6 bước từ dưới lên trên:

| Bước | Tên Phần Việc | Thời Gian | Việc Cần Làm Cụ Thể | Kết Quả Chạy Thật Sau Khi Xong |
| :-: | :--- | :---: | :--- | :--- |
| **Bước 1** | **Chuẩn hóa `Go Adapter SDK` + Nâng cấp `Gateway-PLC-WMS`** | Tuần 1–3 | Tạo thư viện chung `pkg/adapter-sdk` (Canonical Command/Telemetry JSON/Protobuf, MQTT LWT, Watchdog, Heartbeat, `/healthz`, Goroutine Simulator). Chuyển chính `Gateway-PLC-WMS` (`GANTRY_001`) sang dùng SDK này + thêm **1 Adapter mẫu VDA 5050** (hoặc Virtual 4-Way Shuttle). | 2 loại thiết bị khác hãng (`AS/RS Crane PLC` + `Shuttle/AGV ảo`) cùng nói **1 ngôn ngữ Canonical duy nhất** qua EMQX/NATS! |
| **Bước 2** | **Dựng Hạ tầng Edge + `Safety Supervisor` + `Manual Control UI`** | Tuần 4–6 | Dựng Docker Compose nhẹ trên ổ `E:\` (`PG+TimescaleDB`, `Redis`, `EMQX`, `NATS`, `MinIO`), xây `Safety & Interlock Supervisor` (E-Stop Fast-Path `< 100 ms`), `Device Registry` và màn hình Web nhỏ bấm điều khiển tay (**Manual / Step**) cho cả AS/RS lẫn Shuttle/AGV. | Từ 1 màn hình Web duy nhất, bấm lệnh chạy tay được cả Cầu trục AS/RS (qua PLC S7) lẫn xe tự hành, bấm 1 nút E-Stop dừng tất cả `< 100 ms`. |
| **Bước 3** | **`Spatial Engine` (Affine + Graph 2D/3D) + `Map Studio (PixiJS)`** | Tuần 7–11 | Xây `Spatial Engine` lưu bản đồ trên PostgreSQL + bảng quy đổi tọa độ Affine đa hãng; xây Web Map Studio bằng **PixiJS 2D** (tự sinh lưới kệ 4-Way Shuttle/ASRS, import `.dxf`/`.map` JSON, vẽ vùng cấm/vùng an toàn `SafeArea`, Publish & Rollback). | Tự vẽ/nhập mặt bằng xưởng đa tầng, ghép chung tọa độ của khu AS/RS và khu AGV/Shuttle lên cùng 1 màn hình 2D mượt 60 FPS. |
| **Bước 4** | **`Real-Time Fleet & Traffic Engine` (SIPP + Unloop + Handover)** | Tuần 12–17 | Xây động cơ giao thông trong RAM + Redis Lua: tìm đường **SIPP Space-Time**, khóa trượt Base/Horizon (`PreApplyCmd`), `Hungarian Matcher`, giải vòng lặp `Deadlock Unloop`, bắt tay trạm 6 pha (`NearlyArrive`), quản lý sạc 3 ngưỡng và Deep-Lane Shuffle. | Chạy **Digital Twin 20–30 xe ảo + AS/RS + Thang nâng** liên tục 24h trên PC công ty: 0 va chạm, 0 deadlock, hiển thị live trên PixiJS. |
| **Bước 5** | **`Macro Workflow Engine (Temporal)` + `Rule Engine (Google CEL)`** | Tuần 18–22 | Cắm `Temporal (Go SDK)` để nối chuỗi đa hãng tự động (VD: *AS/RS xuất pallet → Băng tải → Cửa cuốn tự mở → AGV hãng A chở sang trạm Robot Arm*), kết hợp `Google CEL` viết luật chọn xe/chọn ô lưu trữ không cần sửa code lõi. | Tạo 1 phiếu liên chuỗi 4 thiết bị khác hãng — nếu 1 thiết bị giữa chừng báo lỗi, Temporal tự tạm dừng, gửi cảnh báo và chạy tiếp chính xác khi xử lý xong! |
| **Bước 6** | **`Replay Studio`, `Zone-Scoped RBAC`, `Optional WMS` & Pilot Xưởng Thật** | Tuần 23–30 | Hoàn thiện **Replay Studio** (đọc TimescaleDB tua `0.5x–16x`), phân quyền **Zone-Scoped RBAC + Audit Log**, giao diện 3D Viewer (Three.js Read-Only), cổng tích hợp WMS thật (hoặc bật Module WMS cơ bản) và đóng gói triển khai lên Server vật lý xưởng theo `docs/07`. | Đạt nghiệm thu FAT/SAT ngoài xưởng thật, sẵn sàng nhân bản cho nhiều nhà máy. |
