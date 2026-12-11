# 06. Bản Thiết Kế Tổng Thể & Lộ Trình Triển Khai Dự Án Lớn (Enterprise Master Blueprint)

Tài liệu này định hướng cách biến bộ kiến trúc từ các tài liệu `01`–`05` thành một **dự án sản phẩm công nghiệp hoàn chỉnh (Enterprise RCS / WES Platform)** có khả năng vận hành thực tế 24/7 trên **hạ tầng máy chủ vật lý (On-Premise Bare-Metal Servers)** tại kho và nhà máy, không phụ thuộc vào Megvii hay bất kỳ nhà cung cấp phần cứng đơn lẻ nào.

---

## 1. Thiết Kế 5 Bộ Thuật Toán Lõi (Core Algorithms Blueprint)

Sự khác biệt giữa một phần mềm quản lý thông thường và một nền tảng RCS tầm cỡ công nghiệp nằm ở **5 động cơ thuật toán lõi**. Dự án cần thiết kế chúng như các thư viện độc lập, có thể kiểm thử đơn vị (unit test) và chạy mô phỏng lặp lại xác định (deterministic simulation).

### 1.1. Động Cơ Tìm Đường & Khóa Giao Thông Thời Gian Thực (`traffic-routing-engine`)
- **Mô hình đồ thị:** Đồ thị đa tầng $G = (V, E, L)$ trong đó $V$ là các nút (`map_nodes`), $E$ là cạnh có hướng kèm ràng buộc vận tốc/kích thước/tư thế (`map_edges`), $L$ là liên kết liên tầng (`map_links`).
- **Thuật toán tìm đường theo không-thời gian (Space-Time Pathfinding — SIPP / Windowed A\*):**
  - Trạng thái tìm kiếm không chỉ là `(node_id)` mà là `(node_id, heading_dir, carry_state, time_interval)`.
  - Hàm chi phí tính thực tế theo động học xe:
    $$C(u \to v) = \frac{\text{length}(u, v)}{v_{\max}(u, v)} + t_{\text{accel/decel}} + t_{\text{rotate}}(\Delta\theta, \text{hasPod}) + P_{\text{congestion}}(v) + P_{\text{conflict}}(v, t)$$
  - Trong đó $t_{\text{rotate}}$ phạt nặng các thao tác xoay tại chỗ khi xe đang chở pallet (`allow_pod_rotate = false` thì cấm xoay trên nút đó), $P_{\text{congestion}}$ cộng chi phí từ bản đồ nhiệt mật độ xe (`naviHeatMap`), giúp xe tự tránh hành lang đang đông.
- **Chiến lược cấp khóa trượt (Rolling Horizon Reservation — Base vs. Horizon):**
  - Tại mỗi chu kỳ cập nhật vị trí (100–200 ms), hệ thống chỉ cấp khóa độc quyền (**Base / `released = true`**) cho một cửa sổ phía trước xe (thường từ **2 đến 5 nút**, đủ dài hơn quãng đường phanh an toàn $d_{\text{brake}} = \frac{v^2}{2a} + v \cdot t_{\text{latency}} + d_{\text{margin}}$).
  - Phần còn lại của lộ trình gửi dưới dạng **Horizon (`released = false`)**. Khi xe vừa hoàn toàn thoát khỏi nút $u$ (xác nhận theo hình bao thân xe + pallet, gọi là **Swept Volume / Footprint Clearance**), khóa của $u$ lập tức được giải phóng để xe sau đi vào → tối đa hóa lưu lượng tại các nút giao (intersection).

### 1.2. Thuật Toán Điều Phối Làn Sâu Cho Kho 4-Way Pallet Shuttle (`Deep-Lane Scheduling`)
*(Kế thừa trực tiếp bài toán kho mật độ cao `PS_AISLE` + `block_ratio` đã khảo sát từ Hà Đồ)*
- Trong kho 4-Way Shuttle, nhiều pallet xếp nối đuôi nhau trong cùng 1 làn sâu (`seq_order = 1..N`), chỉ mở ở 1 đầu (`single_lane`) hoặc 2 đầu (`dual_lane`).
- **Bài toán Pallet Cản Đường (Blocker Relocation / Shuffle):**
  - Khi WMS yêu cầu xuất pallet ở vị trí sâu $k$, nếu các vị trí $1 \dots (k-1)$ đang có pallet khác chắn:
    1. **Kiểm tra 2 đầu (với Dual-Lane):** So sánh số pallet cản từ đầu A vs đầu B để chọn hướng xuất ít thao tác đảo hàng nhất.
    2. **Sinh chuỗi Shuffle Tasks tự động:** `Order & Task Orchestrator` tự tạo các sub-task di chuyển pallet cản sang ô trống tối ưu gần nhất (cùng tầng, ưu tiên làn còn trống nhiều nhất và không chắn đơn xuất sắp tới), thiết lập `task_dependency` kiểu `FINISH_TO_START` trước khi xuất pallet mục tiêu.
    3. **Khóa làn (Aisle Directional Lock):** Toàn bộ `map_zone` loại `PS_AISLE` áp dụng khóa có hướng (hoặc `MUTEX`) tránh 2 xe shuttle đi ngược chiều mắc kẹt trong cùng 1 làn sâu không có đường rẽ.

### 1.3. Bộ Điều Phối Gán Xe Toàn Cục (`fleet-dispatch-service`)
- Thay vì gán xe tham lam "ai rảnh trước nhận trước" (dễ gây hiện tượng xe xa chạy xuyên kho còn xe gần vừa xong việc lại ngồi không), chạy chu kỳ **Global Batch Matching mỗi 1–2 giây**:
  - Thu thập tập $T$ các `Step` đang ở trạng thái `READY` và tập $R$ các xe đủ điều kiện (`IDLE`, hoặc đang chạy rỗng với `can_be_preempted = true`, pin $\ge \text{SOC}_{\min}$, đúng `fleet_group`, hỗ trợ `layout_id`).
  - Gọi gRPC sang `traffic-routing-engine` tính ma trận chi phí thực tế $M[r, t]$ (thời gian di chuyển ước tính + chi phí đổi tầng nếu có).
  - Giải bài toán gán tối ưu bằng thuật toán **Hungarian / Jonker-Volgenant** (độ phức tạp $O(n^3)$, với $n = 200$ xe mất `< 5 ms`), có cộng trọng số **chống đói nhiệm vụ (Aging Weight)** cho các đơn chờ lâu và ưu tiên `priority` từ WMS.
- **Lập lịch sạc thông minh (Smart Energy Manager):**
  - 3 ngưỡng pin cấu hình theo từng `device_model`:
    - `SOC_CRITICAL` (VD `< 15%`): Cưỡng chế sạc ngay, không nhận đơn mới.
    - `SOC_OPPORTUNISTIC` (VD `15%–60%`): Khi kho nhàn rỗi và có trụ sạc trống, chủ động cho xe đi sạc tranh thủ; **cho phép hủy sạc ngay** khi có đơn gấp nếu `SOC >= SOC_MIN_WORK` (VD `30%`).
    - `SOC_FULL` (VD `95%`): Tự rời trụ sạc về vùng chờ (`REST`) nhường trụ cho xe khác.

### 1.4. Bộ Phát Hiện & Giải Vòng Lặp Kẹt Xe (`Deadlock & Unlooping`)
- **Tầng 1 — Phòng ngừa (Prevention):** Cấm xe tiến vào nút giao (intersection) nếu không đủ chỗ thoát phía sau; áp dụng khóa vùng `traffic_segment` cho hành lang 1 chiều hẹp (`ALLEY_HUTONG`) và cửa ra vào thang nâng.
- **Tầng 2 — Phát hiện thời gian thực (Detection):** Duy trì Wait-For Graph trong RAM mỗi 500 ms; dùng thuật toán Tarjan tìm thành phần liên thông mạnh (SCC) có kích thước $\ge 2$ hoặc xe chờ quá ngưỡng `block_timeout_sec`.
- **Tầng 3 — Giải phóng tự động (Resolution):**
  - Ưu tiên 1: **Re-route** — Tìm đường vòng khác cho 1 xe trong chu trình với chi phí tăng thêm nhỏ nhất.
  - Ưu tiên 2: **Temporary Sidestep (Né tạm)** — Tìm nút tránh (`allow_avoid = true`) gần nhất ngoài chu trình cho xe không tải (hoặc xe ưu tiên thấp hơn), phát lệnh `is_unloop = true`, sau khi xe kia qua xong tự động `auto_resume`.
  - Ưu tiên 3: **Escalation** — Nếu không tìm được phương án sau $N$ chu kỳ (VD bị kẹt vật lý do hàng rơi), phát cảnh báo `CRITICAL` lên màn hình 2D kèm danh sách xe tham gia vòng lặp để vận hành viên can thiệp bằng 1 nút bấm.

### 1.5. Máy Trạng Thái Liên Động PLC & Thang Nâng (`Deterministic Handshake FSM`)
- Mọi tương tác với PLC (thang nâng, băng tải, cửa tự động, cửa an toàn) chạy qua **State Machine xác định có Timeout & Idempotent WorkID**, tuyệt đối không gửi xung mù (fire-and-forget):
  - **Cơ chế bắt tay 4 pha (4-Way PLC Handshake):**
    1. RCS ghi `WorkID` + tham số + bật cờ `WCS_DataUpdate = 1`.
    2. PLC đọc, xác thực và phản hồi `PLC_RunningWorkID == WorkID` + `PLC_Ack = 1`.
    3. RCS hạ cờ `WCS_DataUpdate = 0`.
    4. PLC hoàn tất chu trình vật lý, ghi `PLC_FinishedWorkID == WorkID` + `PLC_WorkStatus = DONE`.
  - Chống lặp khi mất mạng giữa chừng: Nếu `device-gateway` restart và đọc thấy `PLC_RunningWorkID == step.work_id`, hệ thống tự động nối lại pha chờ hoàn tất thay vì phát lệnh chồng làm kẹt cơ khí!

---

## 2. Kiến Trúc Triển Khai Máy Chủ Vật Lý Production (On-Premise Bare-Metal HA)

Vì hệ thống vận hành thực tế trên **máy chủ vật lý đặt ngay tại kho/nhà máy** (không phụ thuộc kết nối Internet công cộng và yêu cầu dừng máy tối thiểu), kiến trúc hạ tầng vật lý được thiết kế chuẩn công nghiệp như sau:

```mermaid
flowchart TB
    subgraph IT_VLAN["IT / Office VLAN (10.10.0.0/24)"]
        WMS_Ext["WMS / ERP / MES"]
        Ops_PC["Trạm Điều Hành 2D/3D & PDA"]
    end

    subgraph FW["Core Switch / Firewall (L3 ACL + Dual Uplink)"]
        VIP["Virtual IP Keepalived VRRP (10.20.0.10)"]
    end

    subgraph Cluster["Cụm Máy Chủ Vật Lý On-Premise (2-Node Active-Standby hoặc 3-Node HA)"]
        Node1["Physical Server 01 Primary (Dual PSU, RAID-10 NVMe, 10GbE Bond)"]
        Node2["Physical Server 02 Standby/Active (Dual PSU, RAID-10 NVMe, 10GbE Bond)"]
        Node3["Physical Server 03 Witness & Analytics (Quorum, TSDB, OpenSearch, Backup)"]
    end

    subgraph OT_VLAN["OT / Industrial Automation VLAN (192.168.100.0/22)"]
        AP["Industrial Wi-Fi 6 / 5G Private APs (Fast Roaming 802.11r/k/v)"]
        Robots["AGV / AMR / 4-Way Pallet Shuttles"]
        PLCs["PLC Network Wired Ethernet (Elevators, Conveyors, Safe Doors, Chargers)"]
    end

    WMS_Ext --> VIP
    Ops_PC --> VIP
    VIP --> Node1
    VIP -. "Auto Failover < 3s" .-> Node2
    Node1 <--> Node2
    Node1 <--> Node3
    Node2 <--> Node3

    Node1 <--> AP
    Node2 <--> AP
    AP <--> Robots
    Node1 <--> PLCs
    Node2 <--> PLCs
```

### 2.1. Cấu Hình Phần Cứng Đề Xuất Theo Quy Mô Kho

| Quy Mô Kho | Số Lượng Thiết Bị | Hạ Tầng Máy Chủ Vật Lý Khuyến Nghị | Mô Hình HA |
| :--- | :--- | :--- | :--- |
| **Cỡ Nhỏ / Showroom / Pilot** | `< 30` robot + `< 5` PLC | **1 Server vật lý** (16 vCPU, 64 GB RAM, 2×1 TB NVMe RAID-1) + 1 UPS Online 3 kVA. | Single-Node Docker Compose + Backup tự động sang NAS. |
| **Cỡ Trung (Kho Sản Xuất 24/7)** | `30 – 150` robot + `5 – 20` PLC | **2 Server vật lý** (32 vCPU, 128 GB RAM, RAID-10 NVMe, Dual NIC 10GbE) + **1 Mini-Server Witness** (chống Split-Brain). | **K3s 3-Node HA**: PostgreSQL Patroni Sync/Async, Redis Sentinel, EMQX Cluster, Traffic Engine Leader Election. |
| **Cỡ Lớn (Mega Distribution Center)** | `150 – 500+` robot + `20+` PLC | **3–5 Server vật lý** (tách riêng node Real-Time Control Plane với node Data/Telemetry/ES). | **Kubernetes HA Multi-Region Sharding** (phân mảnh `traffic-routing-engine` theo từng `region_id`). |

### 2.2. Kịch Bản Dự Phòng & Bảo Vệ Vật Lý Bắt Buộc
1. **Phân tách mạng vật lý (Dual NIC):** Card mạng `bond0` nối **IT VLAN** (WMS, trình duyệt điều hành); card mạng `bond1` nối **OT VLAN** (Wi-Fi công nghiệp cho robot & mạng dây Ethernet cho PLC). Bật ACL cấm thiết bị OT truy cập trực tiếp Database/WMS.
2. **Mất điện & UPS Graceful Safe-Stop:** Kết nối cổng giám sát UPS (NUT / SNMP) vào cụm server; khi mất điện lưới > 30 giây, hệ thống tự động phát lệnh dừng an toàn cho toàn bộ robot tại nút gần nhất (không dừng giữa giao lộ/cửa thang), lưu checkpoint và tắt sạch DB.
3. **Đồng bộ thời gian tuyệt đối (Chrony NTP nội bộ):** Mọi server, PLC, robot và trạm điều hành phải đồng bộ NTP với nhau (sai lệch `< 5 ms`) để log truy vết, khóa giao thông theo thời gian và phát lại TESPlay chính xác tuyệt đối (điểm rất hay của Megvii khi chạy `chrony-server` nội bộ).

---

## 3. Tech Stack & Cấu Trúc Monorepo Đề Xuất Cho Dự Án Lớn

### 3.1. Lựa Chọn Công Nghệ Tối Ưu Cho Độ Tin Cậy & Tốc Độ Phát Triển

| Tầng Hệ Thống | Công Nghệ Khuyến Nghị | Lý Do Chọn |
| :--- | :--- | :--- |
| **Core Backend Microservices** | **Go 1.23+** (Echo/Fiber + gRPC + pgx) | Hiệu năng cao, goroutine cực hợp cho concurrency I/O (hàng trăm kết nối robot/PLC), binary nhẹ triển khai on-premise đơn giản (cùng ưu thế đã kiểm chứng ở Megvii). |
| **Traffic & Routing Engine** | **Rust** (hoặc **Go** tối ưu zero-allocation) | Xử lý đồ thị thời gian thực không bị GC spike, bảo đảm độ trễ p99 `< 20 ms` cho tìm đường & giải deadlock quy mô lớn. |
| **Device Gateway & PLC Drivers** | **Go** (VDA 5050 MQTT, `gos7`, `goburrow/modbus`, SLMP, `gopcua`) | Thư viện giao thức công nghiệp mạnh, dễ đóng gói driver plugin và chạy simulator tích hợp. |
| **Frontend 2D/3D Live Console & Replay** | **React 19 + TypeScript + PixiJS (WebGL 2D) / Three.js (3D)** | Render mượt 500+ robot + 20.000 nút bản đồ ở 60 FPS mà không bị nghẽn DOM/SVG. |
| **Database & Middleware** | **PostgreSQL 16**, **Redis 7**, **EMQX 5**, **NATS JetStream (hoặc NSQ)**, **TimescaleDB**, **OpenSearch**, **MinIO** | Hệ sinh thái mã nguồn mở hoàn toàn, không bị khóa license, vận hành bền bỉ trên máy chủ vật lý on-premise. |
| **API & Event Contracts** | **Protobuf v3 (Buf)** cho gRPC, **OpenAPI 3.1** cho REST, **AsyncAPI 3.0** cho MQTT/MQ | Code-gen tự động SDK cho backend/frontend/simulator, loại bỏ lỗi lệch schema giữa các team. |

### 3.2. Cấu Trúc Thư Mục Monorepo Chuẩn Sản Phẩm

```text
smart-rcs-platform/
├── api/
│   ├── proto/                 # Định nghĩa gRPC nội bộ (traffic.proto, dal.proto, fleet.proto)
│   ├── openapi/               # Đặc tả RESTful OpenAPI 3.1 (wms-api.yaml, ops-api.yaml)
│   └── asyncapi/              # Đặc tả MQTT VDA 5050 & Message Queue Event Bus
├── services/
│   ├── map-topology/          # Quản lý bản đồ đa tầng, versioning, validation đồ thị
│   ├── order-orchestrator/    # Quản lý Task/Step DAG, Station Handover, Outbox Webhook
│   ├── fleet-dispatch/        # Global Matcher, Charging, Homing, Fleet Groups
│   ├── traffic-engine/        # Space-Time A*, Zone/Segment Lock, Deadlock Solver, SafeArea
│   ├── device-gateway/        # DAL: VDA 5050, TCP Binary, S7, Modbus, SLMP, OPC-UA, Simulator
│   ├── telemetry-replay/      # 2D Snapshot/Delta Aggregator, TimescaleDB Writer, KPI Engine
│   ├── plugin-runtime/        # Sandbox WASM/QuickJS chạy quy tắc dự án tùy biến
│   └── auth-iam/              # RBAC, OAuth2/JWT, API Keys, Audit Trail
├── pkg/                       # Thư viện dùng chung (snowflake, telemetry/otel, canonical models, outbox)
├── web/
│   ├── ops-console/           # Web 2D/3D giám sát thời gian thực, quản lý bản đồ, xử lý sự cố
│   └── replay-studio/         # Web phát lại lịch sử vận hành & kịch bản mô phỏng
├── simulator/
│   └── virtual-warehouse/     # Bộ giả lập 50–500 robot + thang nâng + băng tải ảo kiểm thử tải
├── deploy/
│   ├── docker-compose/        # Bộ chạy phát triển & kho cỡ nhỏ / showroom
│   ├── k3s-baremetal/         # Helm charts + Terraform/Ansible triển khai cụm máy chủ vật lý HA
│   └── observability/         # Dashboards Grafana, Prometheus Alert Rules, Fluent Bit config
├── migrations/                # SQL Migrations phân theo từng schema (map_db, fleet_dal_db, orchestrator_db, traffic_ops_db)
└── docs/                      # Bộ tài liệu kiến trúc & vận hành (01..06)
```

---

## 4. Lộ Trình Triển Khai 4 Giai Đoạn (9–12 Tháng) & Đội Ngũ

Để giảm thiểu rủi ro khi làm dự án lớn, **nguyên tắc vàng là xây Digital Twin Simulator song song ngay từ Phase 1** — mọi thuật toán giao thông và bàn giao phải chạy ổn định 24 giờ liên tục với 50–200 robot ảo trước khi thử trên 1 robot thật!

| Giai Đoạn | Thời Gian | Mục Tiêu Bàn Giao (Deliverables) | Tiêu Chí Nghiệm Thu (Exit Gate) |
| :--- | :---: | :--- | :--- |
| **Phase 0: Foundation & Contracts** | Tháng 1 | Khởi tạo Monorepo, CI/CD, hạ tầng Docker Compose (PG, Redis, EMQX, NATS/NSQ, MinIO, Grafana), chốt OpenAPI/Protobuf/AsyncAPI và SQL migrations. | Toàn bộ hạ tầng boot bằng 1 lệnh, pipeline test tự động chạy xanh, có Map Editor/Importer đọc được sơ đồ bản đồ chuẩn. |
| **Phase 1: Core MVP + Digital Twin Simulator** | Tháng 2–4 | Hoàn thiện `map-topology`, `order-orchestrator`, `fleet-dispatch`, `traffic-engine` (2D mặt bằng + SIPP + Deadlock cơ bản), `device-gateway` (VDA 5050 + `SimDrv`), Web 2D Live Console (PixiJS). | Chạy mô phỏng **50 robot ảo liên tục 24h** thực hiện 5.000+ nhiệm vụ mà **0 va chạm, 0 deadlock không giải được**, p99 tìm đường `< 20 ms`. |
| **Phase 2: Real Hardware, PLC & Safety Interlock** | Tháng 5–7 | Viết driver thật cho dòng robot mục tiêu (VDA 5050 / TCP), driver PLC (**S7 / Modbus / SLMP**), liên động **Thang nâng + Băng tải + Cửa an toàn (`SafeArea`)**, tích hợp WMS thật qua Outbox Webhook, triển khai thử nghiệm tại 1 khu vực kho thật (Pilot). | Đạt kiểm định **FAT & SAT** với robot thật + PLC thật: E-Stop dừng toàn vùng `< 100 ms`, bàn giao liên tầng đạt tỷ lệ thành công `> 99.5%`, rút dây mạng PLC tự phục hồi không kẹt hàng. |
| **Phase 3: 4-Way Shuttle Deep-Lane, Replay & Plugin** | Tháng 8–10 | Bổ sung thuật toán **Deep-Lane Shuffle (4-Way Shuttle)**, **Replay Studio (TimescaleDB)**, **Plugin Sandbox**, phân tích KPI hiệu suất & bản đồ nhiệt Wi-Fi (`network_check`), tối ưu quy mô 150–300 xe. | Replay tua mượt 16x dữ liệu 15 ngày; Stress test 200 xe ảo + 10 thang nâng đạt thông lượng mục tiêu theo bài toán kho. |
| **Phase 4: Bare-Metal HA Production & Multi-Site** | Tháng 11–12 | Đóng gói triển khai **Ansible + K3s 3-Node Physical HA**, kiểm thử **Chaos Engineering** (rút nguồn đột ngột Server 01 khi robot đang chạy, tự failover sang Server 02), hoàn thiện tài liệu vận hành & bảo mật OT/IT. | Failover tự động `< 5 giây` không mất đơn hàng, không gây va chạm robot; sẵn sàng nhân bản cho nhiều kho/nhà máy. |

### Cơ Cấu Đội Ngũ Khuyến Nghị (Core Team 8–12 Kỹ Sư)
- **1 Principal / System Architect:** Chịu trách nhiệm kiến trúc tổng thể, giao thức chuẩn, review thiết kế & an toàn hệ thống.
- **2 Algorithm Engineers (Traffic / Dispatch / Shuttle):** Chuyên trách `traffic-routing-engine`, SIPP/CBS, Deadlock Solver, Global Matcher và Simulator.
- **2–3 Backend Engineers (Go):** Chuyên trách `map-topology`, `order-orchestrator`, `fleet-dispatch`, `telemetry-replay`, `auth-iam`, tích hợp WMS.
- **2 OT / Embedded / Protocol Engineers:** Chuyên trách `device-gateway` (VDA 5050, TCP Robot, Siemens S7, Modbus, SLMP, thang nâng/băng tải) và chạy thử nghiệm trực tiếp tại hiện trường (on-site commissioning).
- **2 Frontend Engineers (React + PixiJS/WebGL):** Chuyên trách 2D/3D Live Ops Console, Map Editor, Replay Studio, Dashboard cảnh báo.
- **1–2 DevOps / QA Automation Engineers:** Chuyên trách hạ tầng máy chủ vật lý HA (Ansible/K3s), CI/CD, hệ thống kiểm thử mô phỏng tự động 24/7 và Chaos Testing.

---

## 5. Ma Trận Quản Trị Rủi Ro Trọng Yếu Khi Tự Xây Từ Đầu

| Rủi Ro Thực Tế | Mức Độ | Biện Pháp Phòng Ngừa Kỹ Thuật |
| :--- | :---: | :--- |
| **Va chạm vật lý do sai lệch thời gian/mạng lag** | Rất cao | Áp dụng nguyên tắc **2 lớp bảo vệ độc lập**: (1) Phần mềm RCS cấp khóa dựa trên *Swept Volume* + vùng đệm phanh; (2) Phần cứng trên robot bắt buộc có cảm biến LiDAR an toàn (Safety PLC / Bumper) tự phanh độc lập khi có vật cản. |
| **Split-Brain khi failover giữa 2 máy chủ vật lý** | Rất cao | Luôn dùng **3 điểm bỏ phiếu (Quorum 3-node / 2 server + 1 witness)** và **Fencing Token** đơn điệu trên mọi lệnh gửi xuống `device-gateway` — Gateway từ chối ngay mọi lệnh mang token cũ hơn token hiện tại. |
| **Mất đồng bộ trạng thái hàng hóa giữa RCS và PLC** | Cao | Thiết kế bàn giao 4 pha (`4-Way Handshake`) + đọc cảm biến vật lý (`have_cargo`, cảm biến quang) đối chiếu trước khi xác nhận hoàn tất bước; mọi sai lệch lập tức chuyển trạng thái chờ xác minh thủ công thay vì đoán mù. |
| **Phình to phạm vi dự án (Scope Creep) theo từng kho** | Cao | Giữ lõi (Core) tuyệt đối sạch và tổng quát; mọi quy tắc đặc thù của từng khách hàng/nhà máy bắt buộc viết trong **`plugin-workflow-service`** hoặc bảng cấu hình data-driven. |
| **Thiếu robot thật để đội dev phát triển song song** | Trung bình | Xây `SimDrv` (Digital Twin) chạy y hệt giao thức MQTT/TCP và mô phỏng độ trễ, rớt mạng, hết pin, lỗi thang nâng ngay từ Phase 1 để cả đội phát triển và kiểm thử liên tục mà không chờ phần cứng. |
