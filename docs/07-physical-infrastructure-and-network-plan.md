# 07. Kế Hoạch Kiến Trúc Hạ Tầng: Từ Phòng Lab Ảo Trên PC Công Ty Đến Máy Chủ Vật Lý Production

Tài liệu này thiết kế trọn vẹn kiến trúc hạ tầng cho hệ thống điều phối **Kho 4-Way Pallet Shuttle đa tầng + Thang nâng (Elevator) + PLC**, được chia thành **2 giai đoạn liên thông bằng cùng một bộ Docker Compose (0 dòng code phải viết lại khi chuyển sang kho thật)**:

- **Phần A — Phòng Lab Ảo 100% trên PC Công Ty (Phase 0 → Phase 2, Chi phí phần cứng = 0):** Tối ưu trực tiếp theo cấu hình PC hiện có (**Intel Xeon W-1350 6C/12T, 31.7 GB RAM, ổ `E:` 406 GB trống**) để phát triển, chạy mô phỏng 30 xe Shuttle ảo + PLC thang nâng ảo và trình diễn xin duyệt đầu tư.
- **Phần B — Hồ Sơ Hạ Tầng Máy Chủ Vật Lý Production (Phase 3 → Phase 4):** Bản vẽ BOM phần cứng (**1 Physical Server + Backup NAS** cho `< 30` xe Shuttle), phân hoạch **4 VLAN IT/OT**, chuẩn **Wi-Fi 6 kệ thép**, **Backup/Restore NAS**, **UPS Graceful Safe-Stop** và đường nâng cấp lên cụm **HA 2–3 Node** khi mở rộng vượt 30 xe.

---

## 1. Đối Chiếu Thực Tế Tài Nguyên: Máy Ảo Megvii vs. Kiến Trúc Tối Ưu Mới

Dữ liệu đo thực tế từ máy ảo Megvii tham chiếu (`free -h`, `df -h`, `ps -ef`) là cơ sở quan trọng để cắt bỏ sự cồng kềnh khi thiết kế hạ tầng riêng:

| Thành Phần | Megvii Hetu Hiện Tại (Đo Thực Tế Trên VM) | Kiến Trúc Mới (Go + PG/TimescaleDB + NATS + Loki) | Lợi Ích Đạt Được |
| :--- | :--- | :--- | :--- |
| **Tổng cấu hình máy** | 4 vCPU, 15 GiB RAM (active `7.7 GiB` + cache `6.3 GiB`, load avg `6.02`), Disk `89 GB` (dùng `53 GB`) | Chạy nhẹ trên PC công ty (`< 4 GB RAM`), Production dùng 1 Server `16C/32T, 64 GB ECC RAM` | Giảm **> 50% RAM tiêu thụ**, loại bỏ hoàn toàn tình trạng nghẽn CPU. |
| **Database & Time-Series** | MySQL 8.0 + InfluxDB 1.8.10 (2 engine riêng, 3 DB `tes`/`hub_connecter`/`auth`) | **PostgreSQL 16 + TimescaleDB** (gộp OLTP chuẩn hóa + Time-Series Replay 5 Hz trong 1 engine) | Giảm 1 nửa công sức backup/restore sang NAS, truy vấn JOIN + chuỗi thời gian mạnh hơn. |
| **Log & Giám sát** | Elasticsearch 7.16.2 (`-Xms4G -Xmx4G` cố định!) + Telegraf tail file `/data/share/*.txt` | **Vector + Grafana Loki + Prometheus + Grafana** (`< 512 MB RAM`, thu log trực tiếp từ `stdout`) | Tiết kiệm ngay **~3.5 GB RAM** và bỏ hoàn toàn cơ chế ghi/tail file đĩa dễ phình dung lượng (`387 MB` log trên VM). |
| **Message Queue** | Cụm 3 container NSQ (`nsqd`, `nsqlookupd`, `nsqadmin`) chưa nối sâu vào `tes` | **NATS JetStream** (1 binary Go siêu nhẹ `< 128 MB RAM`, hỗ trợ strict ordering, replay & KV) | Tách lỏng hoàn toàn giữa Orchestrator, Traffic Engine, Device Gateway và Telemetry. |
| **Dịch vụ Lõi & Auth** | `tes` Monolith Go + `auth` Java Spring Boot (`-Xmx1G`) + `router` (mount `docker.sock`) | Toàn bộ Microservices viết bằng **Go 1.23+** (kể cả Auth-IAM) + **Envoy/Traefik** (không mount `docker.sock`) | Tiết kiệm thêm `~1 GB RAM` từ JVM, biên dịch nhanh, đóng gói container siêu nhỏ (`15–30 MB`/service). |
| **Dựng Bản Đồ** | Phần mềm Desktop rời xuất `.map`/`.pb` rồi import thủ công | **Web Map Studio** tích hợp chung engine **React + PixiJS** + `4-Way Shuttle Grid/DXF Generator` + Import/Export JSON | Không phải duy trì 2 bộ phần mềm; sửa nháp (`DRAFT → VALIDATE → PUBLISH`) trực tiếp trên trình duyệt. |

---

## 2. Phần A: Hạ Tầng Phòng Lab Ảo 100% Trên PC Công Ty (Zero Hardware Cost)

### 2.1. Kiểm Toán Phần Cứng PC Công Ty & Quy Chuẩn Ổ Đĩa Bắt Buộc

Thông số đo thực tế trên PC công ty hiện tại:
- **CPU:** Intel Xeon W-1350 @ 3.30 GHz (**6 Cores / 12 Threads**) — cấp workstation, thừa sức chạy đồng thời toàn bộ Go Microservices + 30–50 xe Shuttle ảo + WebGL 2D.
- **RAM:** **31.7 GB** (~32 GB).
- **Ổ đĩa:**
  - `C:\` còn trống **`14.2 GB`** / `232.2 GB` (**NGUY HIỂM — tuyệt đối không đặt Docker disk, DB volume hay cache tại `C:\`!**)
  - `D:\` còn trống **`434.8 GB`** / `456.4 GB`
  - `E:\` còn trống **`406.0 GB`** / `475.1 GB` (đang chứa workspace `E:\SYSTEM_MEGVII`)

**3 cấu hình bắt buộc trước khi khởi chạy Docker trên PC công ty:**
1. **Giới hạn tài nguyên WSL2 (`%USERPROFILE%\.wslconfig`)** để giữ `> 18 GB RAM` cho Windows, trình duyệt, IDE và máy ảo tham chiếu:
   ```ini
   [wsl2]
   memory=12GB
   processors=6
   swap=4GB
   autoMemoryReclaim=gradual
   ```
2. **Di dời ổ ảo Docker Desktop (`ext4.vhdx`) & toàn bộ dữ liệu sang ổ `E:\`:**
   - Trong Docker Desktop: `Settings → Resources → Advanced → Disk image location` trỏ sang `E:\DockerData`.
   - Cấu trúc lưu trữ dữ liệu dự án trên ổ `E:\`:
     ```text
     E:\RCS_DATA\
     ├── postgres\          # Dữ liệu PostgreSQL 16 + TimescaleDB
     ├── redis\             # Dữ liệu AOF/RDB Redis 7
     ├── emqx\              # Cấu hình & dữ liệu EMQX 5
     ├── nats\              # JetStream file store
     ├── minio\             # Lưu trữ bản đồ .json/.dxf, log thiết bị, snapshot
     ├── loki-prom\         # Dữ liệu Grafana/Loki/Prometheus
     └── packet-logs\       # Log gói tin Wire Inspector của device-gateway
     ```
3. **Chuyển cache công cụ lập trình sang ổ `E:\` (PowerShell User Env):**
   - `GOPATH=E:\DevCache\go`, `GOMODCACHE=E:\DevCache\go\pkg\mod`, `GOCACHE=E:\DevCache\go-build`
   - `npm config set cache E:\DevCache\npm-cache --global`

### 2.2. Kiến Trúc Phòng Lab Ảo (Software-in-the-Loop) Trên 1 PC

```mermaid
flowchart TB
    subgraph HostPC["PC Cong Ty (Xeon W-1350 6C/12T, 32GB RAM, Du lieu tai E:/RCS_DATA)"]
        subgraph Browser["Trinh Duyet Local (Chrome / Edge)"]
            WebOps["Web 2D Ops Console & Map Studio (React + PixiJS :3000)"]
            ReplayUI["Replay Studio & Fault Injection Panel"]
            GrafanaUI["Grafana Observability (:3001)"]
        end

        subgraph NetCore["Docker Network: rcs-core (Ngan sach < 3.5 GB RAM)"]
            GW["Traefik / Envoy API Gateway (:8080 HTTP/WS & :50051 gRPC)"]
            CoreGo["Go Core Services: Auth, Map, Order, Fleet, Traffic, Telemetry, Plugin"]
            DAL["Go Device Gateway - DAL (:10163 HTTP/WS, :40002 TCP)"]
            PG[("PostgreSQL 16 + TimescaleDB (:5432)")]
            Redis[("Redis 7 (:6379)")]
            EMQX["EMQX 5 (:1883 MQTT / :8083 WS)"]
            NATS["NATS JetStream (:4222)"]
            MinIO["MinIO Object Storage (:9000)"]
            Obs["Prometheus + Loki + Vector (Profile: obs)"]
        end

        subgraph NetOT["Docker Network: rcs-virtual-ot (Profile: sim)"]
            SimPS["Virtual 4-Way Shuttle Fleet (1-30 Xe Ao, TCP :40002 & VDA 5050 MQTT)"]
            SimPLC["Virtual PLC Server (Modbus TCP :5020: Thang nang, Bang tai, SafeDoor)"]
            MockWMS["Mock WMS Load Generator (Nhap/Xuat/Deep-Lane Shuffle)"]
        end
    end

    WebOps --> GW
    WebOps -. "WS MQTT (:8083)" .-> EMQX
    ReplayUI --> GW
    MockWMS --> GW

    GW --> CoreGo
    CoreGo <--> PG
    CoreGo <--> Redis
    CoreGo <--> NATS
    CoreGo <--> MinIO
    CoreGo -. "gRPC E-Stop & Sync" .-> DAL
    DAL <--> NATS
    DAL <--> Redis
    DAL <--> EMQX

    DAL <--> SimPS
    DAL <--> SimPLC
```

### 2.3. Cơ Chế Giả Lập Sát Thực Tế (`Software-in-the-Loop`)
Toàn bộ phòng lab ảo mô phỏng đầy đủ đặc thù vật lý của **Kho 4-Way Pallet Shuttle đa tầng + Thang nâng** để mọi thuật toán lõi chạy y hệt ngoài kho thật:
1. **Virtual 4-Way Pallet Shuttle (`1–30` xe ảo):**
   - Mô phỏng chuẩn động học ray mẹ (`MAIN_RAIL`) và ray con (`SUB_RAIL`): vận tốc rỗng `1.2 m/s`, vận tốc có tải `1.0 m/s`, **thời gian chuyển trục bánh X↔Y `2.5–3.0s`**, **thời gian nâng/hạ pallet `3.0s`**, tiêu hao pin theo quãng đường/tải trọng, sạc pin tại điểm sạc.
   - Tích hợp **Fault Injector** ngay trên Web Console: bấm 1 nút để tiêm lỗi rớt Wi-Fi trong làn sâu, tụt pin đột ngột (kiểm tra `CheckLiftDownPod`), vật cản giả lập, hoặc hỏng xe giữa ray mẹ (kiểm tra `rescue_mode`).
2. **Virtual PLC & Elevator Server (Modbus TCP `:5020`):**
   - Chạy Modbus TCP Server thật trong Docker mở chính xác bộ thanh ghi tham chiếu từ `hub-connecter-init.sql` (`12288..12384`: `LifeCounter`, `CurrentLayer`, `Coordinate`, `HaveCargo`, `HaveCar`, `Left/RightGuardStatus`, `RunningWorkID`, `FinishedWorkID`, `InteractiveStatus`, `SafeDoor`).
   - Nhờ đó, **chính driver Modbus TCP thật trong `device-gateway`** kết nối trực tiếp vào test 4-Way Handshake, Watchdog 1s và liên động dừng an toàn `SafeArea < 100 ms`.
3. **Mock WMS Benchmark Generator:**
   - Tự động bơm chuỗi đơn nhập/xuất/đảo hàng theo tỷ lệ cản (`block_ratio` 20%–60%) ở kho 4–6 tầng để đo thông lượng thực tế (**Pallet/giờ**), hiệu suất thang nâng (so sánh trước và sau khi bật *Elevator Dual-Cycle Pairing*) và quay demo thuyết trình.

### 2.4. Bảng Định Cỡ Container Docker Compose Trên PC Công Ty (`profile: dev-lab`)

| Nhóm Profile | Container | Giới Hạn CPU | Giới Hạn RAM (`mem_limit`) | RAM Thực Chạy Dự Kiến | Port Local |
| :--- | :--- | :---: | :---: | :---: | :--- |
| `core` | `postgres-timescaledb` | 1.5 | 1024 MB | ~350 MB | `5432` |
| `core` | `redis` | 0.5 | 256 MB | ~60 MB | `6379` |
| `core` | `emqx` | 1.0 | 512 MB | ~280 MB | `1883`, `8083`, `18083` |
| `core` | `nats-jetstream` | 0.5 | 256 MB | ~45 MB | `4222`, `8222` |
| `core` | `minio` | 0.5 | 256 MB | ~100 MB | `9000`, `9001` |
| `core` | `api-gateway` (Traefik/Envoy) | 0.5 | 128 MB | ~40 MB | `8080`, `50051` |
| `apps` | `7 Go Services` (`auth`, `map`, `order`, `fleet`, `traffic`, `telemetry`, `device-gateway`) | 2.0 tổng | 1024 MB tổng | ~350–500 MB tổng | `10163`, `40002` (DAL) |
| `apps` | `web-console` (Nginx SPA) | 0.25 | 64 MB | ~20 MB | `3000` |
| `sim` | `virtual-shuttle-fleet` + `virtual-plc` + `mock-wms` | 1.0 | 384 MB | ~120 MB | `5020` (Modbus) |
| `obs` *(tùy chọn)* | `prometheus` + `loki` + `vector` + `grafana` | 1.0 | 768 MB | ~350 MB | `3001`, `9090` |
| **TỔNG CỘNG** | **Full Stack + 30 Xe Ảo + Observability** | **~6 vCPU đỉnh** | **~4.6 GB giới hạn** | **~1.7 – 2.2 GB thực chạy** | Rất mượt trên PC 32 GB RAM |

---

## 3. Phần B: Hồ Sơ Hạ Tầng Máy Chủ Vật Lý Production (1 Server + Backup NAS Cho `< 30` Xe)

Phần này dùng làm **Hồ sơ kỹ thuật mua sắm thiết bị (Procurement Spec) & bản vẽ thi công mạng OT/IT** khi dự án được duyệt triển khai kho thật.

### 3.1. Danh Mục Phần Cứng Chuẩn Công Nghiệp (Hardware BOM)

| STT | Hạng Mục | Thông Số Kỹ Thuật Tối Thiểu (Khuyến Nghị) | Số Lượng | Vai Trò & Lý Do Chọn |
| :-: | :--- | :--- | :---: | :--- |
| **1** | **Physical Rack Server (1U/2U)** | CPU: 1× Xeon Silver 4416+ / EPYC 16C/32T; RAM: **64 GB DDR4/DDR5 ECC**; Disk OS+DB: **2× 1.92 TB Enterprise NVMe (HW RAID-1)**; Disk Log/Replay: **2× 2 TB Enterprise SSD (RAID-1)**; NIC: **4× 1GbE/10GbE** (2× Bond IT, 2× Bond OT); **Dual Redundant PSU**; iDRAC/iLO Out-of-Band. | 1 | Chạy toàn bộ RCS Docker Compose 24/7 với `> 75%` tài nguyên dự phòng; ECC RAM & RAID-1 chống lỗi phần cứng đơn lẻ; 2 cặp NIC tách cứng mạng IT/OT. |
| **2** | **Backup NAS** | 2-Bay hoặc 4-Bay Enterprise NAS (Synology RackStation / TrueNAS), **2× 4 TB Enterprise HDD RAID-1**, 2× 1GbE/2.5GbE. | 1 | Lưu liên tục PostgreSQL WAL archiving (5 phút/lần), snapshot bản đồ, cấu hình và log kiểm toán ngoài máy chủ chính. |
| **3** | **Online UPS (Double-Conversion)** | Công suất **3 kVA** (True Online Sine Wave), tích hợp **SNMP Network Card / USB** tương thích `NUT` (Network UPS Tools). | 1 | Bảo vệ Server + Core Switch + NAS khi mất điện lưới; giữ nguồn tối thiểu 15–20 phút để kích hoạt **Graceful Safe-Stop** cho đội Shuttle. |
| **4** | **Core Managed Switch L3** | 24 hoặc 48 cổng Gigabit + 4 cổng SFP+ 10G, hỗ trợ **802.1Q VLAN, Inter-VLAN ACL, LACP Bonding, PoE+** (cấp nguồn AP), nguồn kép nếu có. | 1 | Phân tách vật lý 4 VLAN IT/OT, nối cáp đồng trực tiếp tới các tủ PLC thang nâng, băng tải và bộ điều khiển Wi-Fi. |
| **5** | **Hệ thống Wi-Fi 6 Công Nghiệp Kệ Thép** | Wi-Fi Controller + Industrial Wi-Fi 6 APs hỗ trợ **802.11r/k/v Fast Roaming (`< 50 ms`)** + **Anten định hướng (Directional Patch Antenna 6–9 dBi)**. | Theo mặt bằng | **Yêu cầu sống còn của kho 4-Way Shuttle:** Kệ thép nhiều tầng tạo hiệu ứng lồng Faraday làm suy hao sóng rất mạnh; phải lắp anten định hướng chiếu dọc các dãy ray mẹ/ray con và khảo sát RF đạt **`RSSI >= -65 dBm`**, **`SNR >= 25 dB`**, **packet loss `< 0.1%`** tại đáy sâu nhất của mọi làn ở mọi tầng. |
| **6** | **Trạm Điều Hành (Ops Workstation)** | PC màn hình lớn 27"–32" (hoặc Dual Monitor FullHD/2K) có GPU tích hợp hỗ trợ WebGL2 cho PixiJS 60 FPS. | 1–2 | Vận hành 2D Live Console, Map Studio, Replay Studio và xử lý sự cố tại kho. |

### 3.2. Sơ Đồ Mạng 4 VLAN, Quy Hoạch IP & Ma Trận Firewall ACL

```mermaid
flowchart TB
    subgraph VLAN10["VLAN 10: IT & WMS (10.10.10.0/24)"]
        WMS["WMS / ERP Server (10.10.10.50)"]
        OPS["Tram Dieu Hanh WebGL & PDA (10.10.10.100-150)"]
    end

    subgraph VLAN40["VLAN 40: MGMT & Backup (10.10.40.0/24)"]
        NAS["Backup NAS (10.10.40.20)"]
        OOB["iDRAC/IPMI (10.10.40.11) & UPS SNMP (10.10.40.30)"]
    end

    subgraph CoreSW["Core Managed L3 Switch + ACL (Chrony NTP Local)"]
        SRV["Physical RCS Server - Ubuntu 24.04 LTS + Docker Compose"]
    end

    subgraph VLAN20["VLAN 20: OT-Robot Wi-Fi (192.168.20.0/23)"]
        AP["Wi-Fi 6 Directional APs (192.168.20.10-50)"]
        PS["Doi Xe 4-Way Shuttle (192.168.21.1-50 DHCP Static)"]
    end

    subgraph VLAN30["VLAN 30: OT-PLC Wired (192.168.30.0/24)"]
        ELE["PLC Thang Nang (192.168.30.10-19)"]
        CONV["PLC Bang Tai & Tu Dien (192.168.30.20-39)"]
        SAFE["Safety PLC - SafeDoor / E-Stop / Andon (192.168.30.40-49)"]
        CHG["Tru Sac Tu Dong (192.168.30.50-69)"]
    end

    WMS --> CoreSW
    OPS --> CoreSW
    CoreSW --- SRV
    SRV --- NAS
    SRV --- OOB
    CoreSW --> AP
    AP <--> PS
    CoreSW <--> ELE
    CoreSW <--> CONV
    CoreSW <--> SAFE
    CoreSW <--> CHG
```

**Ma trận Firewall ACL Inter-VLAN (Nguyên tắc Default Deny — Chỉ mở đúng cổng cần thiết):**

| Nguồn (Source) | Đích (Destination) | Giao Thức & Cổng Cho Phép | Mục Đích | Quy Tắc Chặn Bắt Buộc |
| :--- | :--- | :--- | :--- | :--- |
| `VLAN 10` (WMS / Ops PC) | `RCS Server (bond0 IT)` | `TCP 443` (HTTPS/WSS), `TCP 8084` (EMQX WSS TLS) | API WMS, Web Console, Live 2D WS | Chặn toàn bộ cổng DB (`5432`), Redis (`6379`), NATS (`4222`), PLC (`102`/`502`). |
| `RCS Server (bond0 IT)` | `VLAN 10` (WMS) | `TCP 443` (Outbound HTTPS) | Outbox Webhook báo trạng thái Task/Pallet | — |
| `VLAN 20` (4-Way Shuttles) | `RCS Server (bond1 OT)` | `TCP 40002` (hoặc `40802` TLS), `TCP 1883/8883` (EMQX), `TCP 8080/9000` (tải Map), `UDP 123` (NTP) | Kết nối điều khiển DAL, telemetry, tải gói bản đồ, đồng bộ giờ | **CẤM TUYỆT ĐỐI** `VLAN 20 → VLAN 10`, `VLAN 20 → VLAN 40`, và `VLAN 20 → Internet`. |
| `RCS Server (bond1 OT)` | `VLAN 30` (PLCs) | `TCP 102` (Siemens S7), `TCP 502` (Modbus TCP), `TCP 5007` (Mitsubishi SLMP), `TCP 4840` (OPC-UA) | Device Gateway đọc/ghi thanh ghi Thang nâng, Băng tải, SafeDoor | **CẤM TUYỆT ĐỐI** `VLAN 30 → VLAN 10` và `VLAN 30 → Internet`. |
| `RCS Server (VLAN 40)` | `Backup NAS` & `UPS` | `TCP 2049` (NFSv4) / `TCP 22` (SFTP/Borg), `UDP 161` (SNMP UPS) | Sao lưu WAL/Snapshot sang NAS, đọc trạng thái ắc quy UPS | Chỉ cho phép quản trị viên truy cập `VLAN 40`. |

### 3.3. Chuẩn Hóa OS Host, Thứ Tự Khởi Động & Định Cỡ Production (`docker-compose.prod.yml`)
- **Hệ điều hành:** Ubuntu 24.04 LTS Server (Minimal), kích hoạt `chrony` làm **Local NTP Server** cho cả 4 VLAN (đảm bảo sai lệch đồng hồ giữa Server, PLC và xe `< 5 ms`), cấu hình `vm.swappiness=1`, `net.core.somaxconn=65535`, `fs.file-max=2097152`, giới hạn `docker` JSON log rotation (`max-size: 50m`, `max-file: 5`).
- **Thứ tự khởi động xác định (`depends_on: condition: service_healthy`)** thay thế `rank` + `pre-run-hook` phức tạp của Megvii:
  1. **Lớp 1 (Infra):** `postgres-timescaledb`, `redis`, `emqx`, `nats-jetstream`, `minio`
  2. **Lớp 2 (Foundation & DAL):** `auth-iam`, `map-topology`, `device-gateway`, `telemetry-replay`, `plugin-runtime`
  3. **Lớp 3 (Real-Time Control):** `traffic-routing-engine`, `fleet-dispatch`, `order-orchestrator`
  4. **Lớp 4 (Edge & UI):** `api-gateway`, `web-console`, `prometheus`, `loki`, `vector`, `grafana`
- **Ngân sách tài nguyên trên Server 64 GB RAM:** Tổng `mem_limit` toàn bộ 18 container ở bản Production là **`~24 GB`** (PostgreSQL+TimescaleDB `12 GB`, Redis `2 GB`, EMQX `2 GB`, NATS `1 GB`, 7 Go services `4 GB`, Observability `3 GB`), luôn giữ trống **`~40 GB RAM`** cho OS Page Cache và tải đỉnh.

### 3.4. Chiến Lược Backup/Restore Với NAS & Quy Trình UPS Graceful Safe-Stop

| Kịch Bản | Mục Tiêu (SLA) | Cơ Chế Thực Thi Tự Động |
| :--- | :---: | :--- |
| **Sao lưu CSDL liên tục sang NAS** | **RPO $\le 5$ phút** | `pgBackRest` đẩy WAL log của PostgreSQL sang NAS (`VLAN 40`) mỗi 5 phút + Full Base Backup tự động lúc 02:00 sáng hàng ngày (lưu 30 ngày) + đồng bộ ngay mỗi khi Publish bản đồ mới. |
| **Khôi phục sau hỏng ổ đĩa/lỗi DB** | **RTO $\le 15$ phút** | Script phục hồi tự động `scripts/restore-from-nas.sh` dựng lại Docker stack + nạp Base Backup + replay WAL tới thời điểm gần nhất; diễn tập test phục hồi 1 lần/tháng trên môi trường staging. |
| **Mất điện lưới (UPS NUT Automation)** | **0 va chạm / 0 mất dữ liệu** | `T+0s`: UPS báo `ONBATT` → gửi cảnh báo ĐỎ lên Ops Console & Telegram/Zalo.<br/>`T+30s`: Tự động gọi API tạm dừng nhận đơn WMS mới (`drain mode`).<br/>`T+60s`: `traffic-routing-engine` đưa toàn bộ Shuttle dừng tại nút an toàn (ngoài cửa thang nâng & ngã tư), hoàn tất hạ pallet nếu đang lơ lửng.<br/>`T+120s`: Ghi checkpoint trạng thái cuối, flush PostgreSQL WAL sang NAS và thực hiện `shutdown -h now` an toàn trước khi UPS cạn pin. |

---

## 4. Chuyển Đổi Từ PC Virtual Lab → Physical Server & Đường Nâng Cấp HA (Scale-Out Path)

### 4.1. Danh Mục Thay Đổi Khi Chuyển Từ PC Công Ty Lên Server Kho Thật (0 Dòng Code Lõi Phải Sửa)

| Hạng Mục | Trên PC Công Ty (`dev-lab`) | Trên Server Vật Lý Kho Thật (`prod`) |
| :--- | :--- | :--- |
| File khởi chạy | `docker compose --profile sim up -d` | `docker compose -f compose.yml -f compose.prod.yml up -d` |
| File cấu hình `.env` | `E:\RCS_DATA`, `localhost`, TLS tắt để debug | `/mnt/rcs-data`, IP 4 VLAN, TLS 1.3 + MQTT ACL bật |
| Chế độ thiết bị (`devices.execution_mode`) | `SIMULATOR` (`Virtual Shuttle` + `Virtual Modbus PLC`) | `REAL` (Driver xe Shuttle thật + PLC S7/Modbus/SLMP thật) |
| Dữ liệu Bản đồ | Xuất gói `map-bundle.json` từ Web Map Studio trên PC | Import chính gói `map-bundle.json` đó vào Server Production |
| Mã nguồn Go & React/PixiJS | **Giữ nguyên 100%** | **Giữ nguyên 100%** |

### 4.2. Đường Nâng Cấp Không Viết Lại Code Khi Kho Mở Rộng Vượt 30 Xe (Multi-Node HA)
Vì toàn bộ kiến trúc đã tách sẵn trạng thái nóng (`Redis`), hàng đợi sự kiện (`NATS JetStream`) và phân tách microservice từ ngày đầu, khi doanh nghiệp nâng cấp lên kho lớn `30–150+` xe cần uptime `99.95%`:
1. Bổ sung thêm **1 Physical Server thứ 2** (cấu hình tương đương) + **1 Mini-Server Witness** (làm trọng tài chống Split-Brain).
2. Chuyển lớp điều phối container từ Docker Compose sang **K3s 3-Node HA** (dùng chung Docker images đã build).
3. Kích hoạt **Keepalived VRRP Virtual IP** cho `api-gateway`, **PostgreSQL Patroni Sync/Async Replication**, **Redis Sentinel**, **EMQX Cluster 2-Node**, và **Leader Election + Fencing Token** đã thiết kế sẵn trong `traffic-routing-engine` & `device-gateway` (failover tự động `< 5 giây`).
