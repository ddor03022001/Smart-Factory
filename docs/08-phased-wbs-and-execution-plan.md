# 08. Kiến Trúc Điều Phối Nâng Cao & Kế Hoạch Triển Khai Chi Tiết 5 Giai Đoạn (WBS + FAT/SAT)

Tài liệu này tổng hợp **kế hoạch thực thi chi tiết (Work Breakdown Structure — WBS)** cho dự án xây dựng nền tảng điều phối **Kho 4-Way Pallet Shuttle đa tầng + Thang nâng + PLC** bằng **Go 1.23+ & React/PixiJS**, theo chiến lược **PC-First Zero CapEx (Phase 0 → Phase 2 chạy 100% trên PC công ty)** để ra sản phẩm mô phỏng hoàn chỉnh trước khi mua sắm và triển khai thiết bị thật (Phase 3 → Phase 4).

---

## 1. Kiến Trúc Điều Phối 4 Tầng Kế Thừa Từ Megvii & 6 Cải Tiến Cốt Lõi

Từ kết quả phân tích sạch hệ thống Megvii Hetu trên máy ảo (dựa trên từ điển trace thực thi `tes-error_i18n_en-US.yaml` dòng 2325–2509, SQL Grafana, `tes-conf.yaml`, `tes-init.sql` và nhật ký `global/dispatch.go`), hệ thống của bạn sẽ **kế thừa toàn bộ 4 tầng tạo nên độ mượt của Megvii**, đồng thời tích hợp **6 cải tiến vượt trội** đặc trị cho bài toán kho 4-Way Shuttle:

```mermaid
flowchart TB
    WMS["Task Intake (WMS / Mock WMS / Web Ops Console)"] --> L1

    subgraph L1["Tang 1: Event-Driven Global Dispatch (200-500ms Micro-Batch)"]
        G1["Load 5 In-Memory Pools: Shuttles, Elevators, Tasks, Pallets, Stations"]
        G2["Pre-Occupy Matching + BookRobot + Auto Cross-Layer Balance"]
        G3["Elevator Dual-Cycle Pairing & Zero-Waste Batch Deep-Lane Shuffle"]
        G4["Just-In-Time Step Split (>20 Safety/Capacity Gates) + CheckLiftDownPod"]
        G1 --> G2 --> G3 --> G4
    end

    L1 --> L2

    subgraph L2["Tang 2: Decision Engine & Command Pipelining"]
        D1["Evaluate 5 Blockers: Robot, SafeArea, Narrow Alley, Door, Forbidden"]
        D2["PreApplyCmd Pipelining (Gui truoc lenh truoc khi xe dung han)"]
        D1 --> D2
    end

    L2 --> L3

    subgraph L3["Tang 3: Station & Elevator Handover FSM"]
        S1["6 Pha Tram: AskForArr -> NearlyArrive -> Arrived -> AskForOperate -> Finish -> Release"]
        S2["3 Buoc Xuyen Cabin Thang Nang: PreMark -> Confirm -> Release"]
    end

    L3 --> L4

    subgraph L4["Tang 4: In-Memory SIPP Traffic & Unloop Engine (< 20ms)"]
        N1["Space-Time Pathfinding (Tinh kem thoi gian doi truc banh X-Y ~3s)"]
        N2["Rolling Horizon Reservation (RAM + Redis Lua) + Auto FindTurnNode"]
        N3["Wait-For Graph: Smart Replan, AdvanceAvoid & Tarjan Deadlock Unloop"]
        N1 --> N2 --> N3
    end

    L4 --> DAL["Tang Rieng Dieu Khien Thiet Bi: device-gateway (DAL)"]
```

### Bảng Tóm Tắt 6 Cải Tiến Vượt Trội Hơn Cơ Chế Gốc Của Megvii

| # | Cơ Chế Của Megvii (Đã Xác Thực) | Hạn Chế Ghi Nhận | Cải Tiến Đưa Vào Dự Án Của Bạn | Tích Hợp Ở Phase |
| :-: | :--- | :--- | :--- | :---: |
| **1** | Khóa giao thông `t_navi` / `t_navi_loop` query MySQL trên đường nóng (`navReserveUseMemory: 0`). | Dễ nghẽn lock DB khi tải cao hoặc khi dọn log lịch sử. | **100% In-Memory Reservation Table** trong `traffic-routing-engine` + **Redis Lua Script**, p99 `< 20 ms`. | Phase 1 |
| **2** | Chiếm nút thuần theo không gian (*Space-Only*) + giải kẹt bị động (*Unloop* sau khi kẹt). | Dễ đối đầu trên ray mẹ hẹp → phải phanh, đổi trục bánh, lùi né tốn 10–20s. | **SIPP Space-Time Pathfinding** tính trước cửa sổ thời gian & thời gian đổi trục X↔Y (~3s) để né từ xa; giữ `Unloop` làm lớp dự phòng. | Phase 1 |
| **3** | `GlobalDispatch` polling 2 giây trong tiến trình monolith chung 20 crontab. | Phản ứng gán đơn trễ đến 2s; GC pause của báo cáo làm giật `PreApplyCmd`. | Cô lập **`traffic-routing-engine`** độc lập, kích hoạt **Event-Driven + Micro-Batch `200–500 ms`** qua NATS JetStream. | Phase 1 |
| **4** | Đảo pallet cản (`moveBlockedPod`) rời rạc từng đơn lẻ. | Có thể cất pallet B đi rồi vài phút sau WMS lại xuất chính pallet B. | **Zero-Waste Batch Deep-Lane Shuffle:** nhìn trước 10–20 đơn xuất để ưu tiên xuất luôn pallet cản nếu cùng lô xuất, tối ưu chọn ô cất tạm. | Phase 2 |
| **5** | Gọi thang nâng tuần tự từng bước, nhiều lượt chạy rỗng 1 chiều. | Hiệu suất thang nâng chỉ ~50% (nút thắt lớn nhất kho đa tầng). | **Elevator Dual-Cycle Pairing:** ghép 1 chuyến nhập lên tầng $k$ kèm ngay 1 chuyến xuất tại tầng $k$ (hoặc $k \pm 1$), giảm **30–40% chạy rỗng thang**. | Phase 2 |
| **6** | App Desktop vẽ bản đồ rời + kiểm tra License Dongle gây crash loop. | Bất tiện khi sửa bản đồ nhỏ; rủi ro sập đột ngột khi lỗi dịch vụ license. | **Web Map Studio (PixiJS) + 4-Way Grid/DXF Generator** tích hợp sẵn; phần mềm lõi tự chủ 100%, không bị khóa dongle. | Phase 1–2 |

---

## 2. Lộ Trình Tổng Thể 5 Giai Đoạn (38 Tuần ~ 9 Tháng)

Lộ trình tách rạch ròi **Cổng Đầu Tư (Investment Gate)** sau Phase 2: bạn hoàn thiện và demo sống toàn bộ phần mềm chạy 30 xe ảo + thang nâng ảo trên PC công ty với **chi phí phần cứng = 0**, chỉ mua sắm máy chủ & phần cứng khi đã chứng minh năng lực và chốt dự án thực tế.

```mermaid
flowchart LR
    P0["Phase 0 (W1-W3, PC Only): Setup O E:, Docker Stack, Monorepo & Contracts"] --> P1["Phase 1 (W4-W12, PC Only): Map, Traffic SIPP, DAL & Virtual Lab 30 Xe"]
    P1 --> P2["Phase 2 (W13-W20, PC Only): Deep-Lane Shuffle, Dual-Cycle, WebGL 2D & Replay"]
    P2 --> GATE{"Cong Duyet Ngan Sach & Mua Thiet Bi"}
    GATE --> P3["Phase 3 (W21-W30, Physical Site): Server + NAS, Xe Shuttle & PLC Thang Nang That"]
    P3 --> P4["Phase 4 (W31-W38, Go-Live): WMS That, Burn-in 72h, Chaos/UPS Drill & SAT"]
```

---

## 3. Bảng WBS Chi Tiết Từng Giai Đoạn (Work Breakdown Structure)

### Phase 0 (Tuần 1–3 | 100% Trên PC Công Ty): Nền Tảng, Môi Trường Ổ `E:` & Hợp Đồng Kỹ Thuật

| Mã WBS | Hạng Mục Công Việc | Phụ Trách | Phụ Thuộc | Sản Phẩm Đầu Ra (Deliverable) | Tiêu Chí Nghiệm Thu (Exit Gate) |
| :---: | :--- | :--- | :---: | :--- | :--- |
| **P0.1** | Thiết lập môi trường phát triển an toàn trên ổ `E:` PC công ty | DevOps / Lead | — | `.wslconfig` (`12 GB RAM, 6 CPU`), chuyển Docker disk & `GOPATH`/`npm` cache sang `E:\`, thư mục `E:\RCS_DATA\` | Ổ `C:` không bị giảm thêm dung lượng khi pull images & build Go/Node. |
| **P0.2** | Khởi tạo Go Monorepo & CI Pipeline local | Backend Lead | P0.1 | Cấu trúc thư mục `api/`, `services/`, `pkg/`, `web/`, `deploy/`, `migrations/`, `Makefile`, linter + unit test CI | `make test` và `make build` chạy xanh dưới 60 giây. |
| **P0.3** | Dựng Docker Compose hạ tầng nhẹ (`dev-lab`) | DevOps | P0.1 | `compose.yml` (`PG 16 + TimescaleDB`, `Redis 7`, `EMQX 5`, `NATS JetStream`, `MinIO`, `Traefik`, profile `obs` với `Loki/Grafana`) | `docker compose up -d` toàn bộ healthy trong `< 30s`, tổng RAM `< 2 GB`. |
| **P0.4** | Chốt bộ Hợp đồng giao tiếp (Contracts-First) | Architect | P0.2 | `api/proto/*.proto` (gRPC nội bộ), `api/openapi/rcs-v1.yaml` (REST), `api/asyncapi/events-v1.yaml` (MQTT VDA 5050 + NATS) | Sinh code stub Go & TypeScript tự động không lỗi (`buf generate`). |
| **P0.5** | Triển khai SQL Migrations chuẩn hóa 4 Schema | Backend | P0.3, P0.4 | Bộ migration `map_db`, `fleet_dal_db`, `orchestrator_db`, `traffic_ops_db` theo `docs/03` + bảng hypertable TimescaleDB | Chạy `migrate up/down` sạch, có seed mẫu 1 kho 4 tầng (ray mẹ/con + 2 thang nâng). |
| **P0.6** | Xây dịch vụ `auth-iam` & `api-gateway` cơ bản | Backend | P0.3, P0.5 | Dịch vụ Auth Go (JWT, RBAC, API Key WMS, Audit Log), định tuyến `Trace-Id` xuyên suốt trên Gateway | Gọi API qua Gateway có kiểm tra JWT, gắn `Trace-Id` vào log JSON. |

---

### Phase 1 (Tuần 4–12 | 100% Trên PC Công Ty): Lõi Bản Đồ, Traffic SIPP, DAL & Phòng Lab Ảo 30 Xe

| Mã WBS | Hạng Mục Công Việc | Phụ Trách | Phụ Thuộc | Sản Phẩm Đầu Ra (Deliverable) | Tiêu Chí Nghiệm Thu (Exit Gate) |
| :---: | :--- | :--- | :---: | :--- | :--- |
| **P1.1** | Dịch vụ `map-topology` đa tầng + 4-Way Grid/DXF Generator | Backend | P0.5 | API quản lý `warehouse/region/map_version/sub_map/node/edge/link/zone/station/segment/safe_area`; bộ sinh lưới kệ 4-Way Shuttle tự động + Import/Export `map-bundle.json` (tương thích cả import mẫu `.map` JSON) | Sinh bản đồ kho 4 tầng × 2.000 ô kệ trong `< 3s`; **Graph Validator** phát hiện 100% lỗi nút cô lập, đứt liên tầng, thiếu chiều mở làn. |
| **P1.2** | Lõi `device-gateway` (DAL) + Pluggable Drivers | OT / Go Dev | P0.4 | Quản lý phiên & Heartbeat Watchdog, `fencing_token` chống lệnh cũ, **Driver VDA 5050 (MQTT)**, **Driver Modbus TCP PLC** (4-Way Handshake + LifeCounter), **Driver TCP `:40002` + Wire Inspector**, E-Stop gRPC `< 100 ms` | Pass bộ test tích hợp TCP/MQTT/Modbus; cắt nguồn/ngắt mạng tự báo `OFFLINE` `< 3s`. |
| **P1.3** | Xây **Virtual Hardware Lab** (30 Shuttle + 2 Thang nâng Modbus ảo) | OT / Algo | P1.2 | `virtual-shuttle` mô phỏng ray mẹ/con, đổi trục bánh `2.5s`, nâng/hạ `3.0s`, pin; `virtual-plc` mở Modbus TCP `:5020` mô phỏng thanh ghi `12288..12384` thang nâng & `SafeDoor` | 30 xe ảo + 2 thang nâng ảo kết nối thật vào `device-gateway`, báo cáo telemetry 5 Hz ổn định. |
| **P1.4** | Xây `traffic-routing-engine` (SIPP Space-Time + `PreApplyCmd`) | Algo Lead | P1.1, P1.2 | Bộ tìm đường SIPP trong RAM (tính kèm thời gian đổi trục bánh X↔Y), khóa trượt Base/Horizon (`RAM + Redis Lua`), `PreApplyCmd` pipelining, `FindTurnNode`, khóa làn 1 chiều `PS_AISLE` | Tìm đường đồ thị 2.000 nút `< 15 ms` p99; xe chạy liên tục qua ngã tư không bị dừng khựng. |
| **P1.5** | Bộ giải kẹt xe & An toàn (`Deadlock Unloop` + `SafeArea`) | Algo | P1.4 | Wait-For Graph + Tarjan Cycle Detection, `Smart Replan`, `AdvanceAvoid`, khóa vùng `SafeArea` liên động dừng đồng bộ Shuttle & Thang nâng | Tiêm 10 kịch bản đối đầu/vòng lặp kẹt xe trong làn hẹp → tự giải phóng 100%; mở `SafeDoor` ảo dừng toàn vùng `< 100 ms`. |
| **P1.6** | Xây `order-orchestrator` (Task→Step DAG + 6-Phase Station Handover) | Backend | P1.1, P1.4 | Phân rã Task → Step DAG liên tầng (`POD_TRANSFER` & `VEHICLE_CROSS_FLOOR`), **20+ cổng kiểm tra Just-In-Time Step Split**, Station Handover 6 pha (có **`NearlyArrive`**) và 3 bước xuyên cabin thang (`PreMark → Confirm → Release`), Outbox Webhook | Chạy thông suốt luồng vận chuyển pallet từ tầng 1 → thang nâng → tầng 4 với 100% nhất quán vị trí pallet. |
| **P1.7** | Xây `fleet-dispatch` (Hungarian Global Matcher + Pin 3 Ngưỡng) | Algo / Backend | P1.4, P1.6 | Event-driven + Micro-batch `300 ms`, `Pre-Occupy`, `bookRobot`, `CheckLiftDownPod`, tự cân bằng xe liên tầng (`CrossLayerSchedule`), quản lý sạc 3 ngưỡng & về điểm nghỉ (`homing`) | Test 1.000 đơn hỗn hợp không xảy ra xe chết pin giữa làn hay bị đói đơn (starvation). |
| **P1.8** | **Kiểm chứng Cột mốc Phase 1 (24h Headless Simulation)** | QA / Algo | P1.3–P1.7 | Kịch bản chạy tự động 24 giờ liên tục với **30 Shuttle ảo + 2 Thang nâng ảo** | **0 va chạm, 0 deadlock treo, 0 lệch vị trí pallet, hoàn thành `>= 5.000` nhiệm vụ.** |

---

### Phase 2 (Tuần 13–20 | 100% Trên PC Công Ty — Cột Mốc Demo Xin Đầu Tư): Deep-Lane, WebGL 2D & Replay

| Mã WBS | Hạng Mục Công Việc | Phụ Trách | Phụ Thuộc | Sản Phẩm Đầu Ra (Deliverable) | Tiêu Chí Nghiệm Thu (Exit Gate) |
| :---: | :--- | :--- | :---: | :--- | :--- |
| **P2.1** | Thuật toán **Zero-Waste Batch Deep-Lane Shuffle** | Algo Lead | P1.6, P1.7 | Tự phát hiện pallet cản trong làn sâu 1 đầu/2 đầu, nhìn trước hàng đợi 10–20 đơn xuất để tránh đảo thừa, tối ưu chọn ô cất tạm có xác suất cản thấp nhất | Giảm `>= 20%` số lượt đảo pallet thừa so với đảo từng đơn rời rạc ở `block_ratio = 40%`. |
| **P2.2** | Thuật toán **Elevator Dual-Cycle Pairing** | Algo | P1.7 | Ghép cặp chuyến nhập lên tầng $k$ kèm chuyến xuất tại tầng $k$ (hoặc $k \pm 1$) để loại bỏ hành trình thang nâng chạy rỗng | Tăng thông lượng tổng kho (Pallet/giờ) thêm `>= 25%` trên cùng số lượng thang nâng. |
| **P2.3** | Dịch vụ `telemetry-replay` (2D Delta Stream + TimescaleDB KPI) | Backend | P1.4, P1.6 | Gộp luồng 5 FPS đẩy EMQX WebSocket (`MonitorFocus` theo tầng, `Snapshot + Delta`), lưu TimescaleDB phục vụ Replay, tính KPI (tỷ lệ chạy rỗng/đầy tải, thời gian chờ thang, heatmap tắc nghẽn) | Độ trễ hiển thị `< 250 ms`, băng thông WS `< 200 KB/s` cho 30 xe. |
| **P2.4** | **Web 2D Ops Console & Web Map Studio (React + PixiJS)** | Frontend | P1.1, P2.3 | Giao diện chuyển tầng 60 FPS hiển thị xe, pallet, đường khóa Base/Horizon, trạng thái thang nâng; tích hợp **Web Map Studio** (`DRAFT → VALIDATE → PUBLISH`, Rollback), bảng điều khiển thủ công (`Manual Control Pad`, `rescue_mode`, khóa điểm/vùng) và **Fault Injection Panel** | Vẽ/sửa bản đồ kho 4 tầng trực tiếp trên trình duyệt; chạy mượt 60 FPS với 30 xe + 2.000 ô kệ. |
| **P2.5** | **Replay Studio (Tương đương TESPlay)** | Frontend / BE | P2.3, P2.4 | Tua lại diễn biến kho theo mốc thời gian từ TimescaleDB với tốc độ `0.5x – 16x`, dừng xem trạng thái khóa & log lệnh tại từng giây | Tua mượt dữ liệu lịch sử 24h không giật, truy vết được nguyên nhân từng điểm chờ. |
| **P2.6** | Dịch vụ `plugin-runtime` & **Mock WMS Benchmark Suite** | Backend | P1.6, P2.1 | Sandbox plugin quy tắc kho tùy biến + bộ Mock WMS tạo tải theo ca làm việc (cao điểm nhập, cao điểm xuất, hỗn hợp) + xuất báo cáo hiệu suất PDF/Grafana | Chạy trọn bộ **Virtual FAT** (bài test #1–#10 ở Mục 4) đạt 100%. |
| **P2.7** | **Cột Mốc Trình Diễn (Executive Demo Gate)** | Lead / PM | P2.4–P2.6 | Demo trực tiếp trên PC công ty + Báo cáo năng lực thông lượng + Hồ sơ BOM mua sắm (`docs/07`) trình Ban Giám Đốc duyệt mua phần cứng | Đạt duyệt ngân sách triển khai Phase 3 (hoặc chốt hợp đồng khách hàng đầu tiên). |

---

### Phase 3 (Tuần 21–30 | Hạ Tầng & Thiết Bị Thật): Server Vật Lý, 1–2 Shuttle Thật & PLC Thang Nâng Thật

| Mã WBS | Hạng Mục Công Việc | Phụ Trách | Phụ Thuộc | Sản Phẩm Đầu Ra (Deliverable) | Tiêu Chí Nghiệm Thu (Exit Gate) |
| :---: | :--- | :--- | :---: | :--- | :--- |
| **P3.1** | Lắp đặt 1 Physical Server + Backup NAS + UPS + Switch 4 VLAN | DevOps / IT | P2.7 | Tủ rack vật lý hoàn chỉnh theo BOM `docs/07`, cấu hình Ubuntu 24.04, Chrony NTP, 4 VLAN ACL, Backup NAS `pgBackRest`, UPS `NUT` | Kiểm tra ACL chặn đúng luồng OT→IT; backup/restore thử nghiệm đạt `RTO <= 15 phút`. |
| **P3.2** | Khảo sát & tối ưu sóng Wi-Fi 6 kệ thép (`RF Site Survey`) | OT / Network | P3.1 | Lắp đặt AP + anten định hướng dọc ray mẹ/con, bản đồ nhiệt `network_check` toàn kho | Đạt `RSSI >= -65 dBm`, roaming `< 50 ms`, mất gói `< 0.1%` tại đáy mọi làn. |
| **P3.3** | Triển khai stack Docker Compose Production từ PC Lab lên Server | DevOps | P3.1 | Cài `docker-compose.prod.yml` (TLS 1.3, MQTT ACL, Secrets), import gói bản đồ kho thật `map-bundle.json` | 100% dịch vụ healthy, 0 dòng code lõi phải sửa khi chuyển từ PC sang Server vật lý. |
| **P3.4** | Hoàn thiện & kiểm thử **Driver Shuttle thật** trên ray tầng trệt | OT / Go Dev | P3.2, P3.3 | Tích hợp đúng tài liệu Protocol Spec chính thức (hoặc VDA 5050) của dòng Shuttle chọn mua vào `device-gateway` | Test 1–2 xe thật trên ray mặt đất có chặn cơ khí (`<= 0.3 m/s`): đăng ký, heartbeat, chạy, đổi trục, nâng/hạ, E-Stop ổn định 100%. |
| **P3.5** | Tích hợp **PLC Thang nâng, Băng tải & Trụ sạc thật** | OT / PLC Eng | P3.3 | Nạp bảng ánh xạ thanh ghi `plc_register_mappings` (S7 / Modbus / SLMP), test 4-Way Handshake + `LifeCounter` Watchdog + cảm biến quang | Chạy 200 chu kỳ nâng/hạ thang liên tiếp tỷ lệ thành công `>= 99.5%`, rút dây mạng PLC tự dừng an toàn không kẹt cơ khí. |
| **P3.6** | Đấu nối & kiểm định cứng **Vùng An Toàn (`SafeDoor` / `E-Stop`)** | OT / Safety | P3.4, P3.5 | Kiểm thử song song Hardwired Safety PLC + phần mềm `SafeArea`, đèn Andon 3 màu | Mở cửa an toàn → toàn bộ Shuttle & Thang nâng trong vùng dừng hẳn `< 100 ms` và đèn báo đúng trạng thái. |
| **P3.7** | Chạy thử nghiệm bàn giao liên tầng thật (1–2 Shuttle + 1 Thang nâng) | Toàn đội | P3.4–P3.6 | Chạy thực tế cả 2 chế độ `POD_TRANSFER` và `VEHICLE_CROSS_FLOOR` có tải pallet thật | Hoàn thành 100 chu kỳ nhập–xuất liên tầng liên tiếp không sự cố cơ khí/lệch mã QR. |

---

### Phase 4 (Tuần 31–38 | Pilot Toàn Kho & Go-Live): WMS Thật, Burn-in 72h & Nghiệm Thu SAT

| Mã WBS | Hạng Mục Công Việc | Phụ Trách | Phụ Thuộc | Sản Phẩm Đầu Ra (Deliverable) | Tiêu Chí Nghiệm Thu (Exit Gate) |
| :---: | :--- | :--- | :---: | :--- | :--- |
| **P4.1** | Tích hợp 2 chiều với WMS / ERP thật | Backend | P3.3 | Kết nối REST API `/api/v1/tasks` (idempotent theo `X-Request-Id`) + Outbox Webhook ký HMAC + đối soát tồn kho vị trí pallet | Đối soát 100% khớp vị trí pallet giữa RCS và WMS sau 500 giao dịch liên tiếp. |
| **P4.2** | Tinh chỉnh hiệu năng & thông số thực địa (Field Tuning) | Algo / OT | P3.7, P4.1 | Tinh chỉnh tốc độ/gia tốc thực tế, ngưỡng sạc 3 mức, trọng số `Dual-Cycle` và `Shuffle` theo đặc thù hàng hóa thật | Đạt thông lượng mục tiêu hợp đồng (Pallet/giờ) ở giờ cao điểm. |
| **P4.3** | Diễn tập sự cố vật lý (**Chaos & Disaster Recovery Drill**) | DevOps / QA | P4.1 | Thực hiện trực tiếp 4 kịch bản: (1) rút cáp mạng PLC thang nâng, (2) tắt 1 AP Wi-Fi giữa làn sâu, (3) ngắt điện lưới test UPS Safe-Stop, (4) phục hồi DB từ NAS | Hệ thống tự phục hồi không va chạm, không mất đơn hàng, `RTO <= 15 phút`. |
| **P4.4** | Chạy tải ổn định **72 Giờ Liên Tục (72h Burn-in Test)** | QA / Ops | P4.2, P4.3 | Vận hành liên tục 3 ca/ngày trong 72h với đội xe đầy đủ (`< 30` xe) | Uptime `>= 99.8%`, không rò rỉ bộ nhớ, không treo khóa giao thông, 0 sự cố mất an toàn. |
| **P4.5** | Nghiệm thu **SAT (Site Acceptance Test)** trọn bộ 15 tiêu chí | PM / Khách hàng | P4.4 | Biên bản ký nghiệm thu 15 bài test ở Mục 4 | 15/15 bài test đạt (Pass 100% nhóm An toàn). |
| **P4.6** | Bàn giao Sổ tay Vận hành (SOP) & Đào tạo nhân sự kho | Lead / OT | P4.5 | Tài liệu SOP xử lý sự cố (cứu hộ xe hỏng `rescue_mode`, reset vị trí pallet, thao tác cửa an toàn, kiểm tra backup NAS) + đào tạo vận hành viên | Đội vận hành kho tự xử lý thành thạo 10 tình huống sự cố phổ biến. |

---

## 4. Bộ 15 Tiêu Chí Nghiệm Thu An Toàn & Hiệu Năng (Virtual FAT & Physical SAT)

| # | Nhóm | Tên Bài Test | Giai Đoạn Kiểm Định | Điều Kiện Đạt (Pass Criteria) |
| :-: | :--- | :--- | :---: | :--- |
| **01** | An toàn | Dừng khẩn cấp `SafeDoor` / `E-Stop` toàn vùng | Virtual FAT (P2) & SAT (P4) | Toàn bộ Shuttle & Thang nâng trong vùng xác nhận dừng `< 100 ms`, không nhận lệnh mới cho tới khi reset an toàn. |
| **02** | An toàn | Chống đâm đối đầu trong làn sâu `PS_AISLE` | Virtual FAT (P2) & SAT (P4) | Bơm 2 lệnh ngược chiều vào cùng làn sâu → khóa làn chặn tuyệt đối xe thứ 2 không tiến vào. |
| **03** | An toàn | Chống va chạm tại ngã tư ray mẹ (`MAIN_RAIL`) | Virtual FAT (P2) & SAT (P4) | 30 xe chạy mật độ cao 24h → 0 vi phạm hình bao (*Swept Volume*), 0 va chạm. |
| **04** | An toàn | Xác thực kép khi xe ra/vào cabin thang nâng | Virtual FAT (P2) & SAT (P4) | Tiêm lỗi lệch tầng (`currentLayer != targetLayer`) hoặc cửa chắn chưa mở → tuyệt đối không cấp lệnh cho xe tiến vào thang. |
| **05** | An toàn | Chống rơi hàng khi mất kết nối PLC giữa chu kỳ | Virtual FAT (P2) & SAT (P4) | Rút cáp mạng PLC khi thang đang chạy → `LifeCounter` dừng, PLC dừng an toàn; cắm lại mạng hệ thống đọc `RunningWorkID` tự nối tiếp không phát lệnh trùng. |
| **06** | Điều phối | Độ mượt chạy liên tục (`PreApplyCmd` Pipelining) | Virtual FAT (P2) & SAT (P4) | Xe chạy thẳng qua 10 nút ray mẹ liên tiếp không phanh dừng từng nút; p99 độ trễ tìm đường `< 20 ms`. |
| **07** | Điều phối | Tự giải vòng lặp kẹt xe (`Deadlock Unloop`) | Virtual FAT (P2) & SAT (P4) | Tạo tình huống 3–4 xe khóa vòng nhau → hệ thống phát hiện trong `< 2s`, đẩy xe né và tự phục hồi 100%. |
| **08** | Điều phối | Đảo pallet cản đường thông minh (`Zero-Waste Shuffle`) | Virtual FAT (P2) & SAT (P4) | Xuất pallet ở vị trí sâu thứ 4 có 3 pallet cản (1 trong số đó thuộc đơn xuất kế tiếp) → ưu tiên xuất luôn pallet cùng lô, cất 2 pallet còn lại vào ô tối ưu. |
| **09** | Điều phối | Ghép chuyến kép thang nâng (`Dual-Cycle Pairing`) | Virtual FAT (P2) & SAT (P4) | Chạy hỗn hợp 50% nhập + 50% xuất → tỷ lệ ghép chuyến kép thang nâng `>= 60%`, giảm rõ rệt hành trình rỗng. |
| **10** | Điều phối | Cân bằng xe liên tầng & Xử lý tụt pin (`CheckLiftDownPod`) | Virtual FAT (P2) & SAT (P4) | Tầng 3 hết xe → tự điều xe từ tầng 2 sang; xe đang cõng pallet tụt pin `< 15%` → hạ hàng an toàn trước khi đi sạc. |
| **11** | Tích hợp | Idempotency & Outbox Webhook với WMS | Virtual FAT (P2) & SAT (P4) | Gửi lặp cùng `X-Request-Id` 5 lần chỉ tạo đúng 1 Task; tắt WMS 10 phút rồi bật lại nhận đủ 100% callback theo đúng thứ tự. |
| **12** | Vận hành | Dựng/Sửa bản đồ & Rollback trên Web Map Studio | Virtual FAT (P2) | Sửa bản nháp, validator chặn đúng lỗi đứt cạnh; Publish sang `v+1` và Rollback về `v` thành công không mất vị trí pallet. |
| **13** | Vận hành | Replay lịch sử 16x & Cứu hộ xe hỏng (`rescue_mode`) | Virtual FAT (P2) & SAT (P4) | Tua lại lịch sử 24h mượt mà; khóa 1 xe lỗi trong làn sâu, chuyển `rescue_mode` kéo ra và trả kho về trạng thái bình thường. |
| **14** | Hạ tầng | Diễn tập mất điện lưới (`UPS Graceful Safe-Stop`) | Physical SAT (P4) | Ngắt điện đầu vào UPS → hệ thống tự ngừng nhận đơn, đưa xe dừng ngoài cửa thang/ngã tư, flush DB sang NAS và tắt máy sạch. |
| **15** | Hạ tầng | Khôi phục thảm họa từ Backup NAS (`DR Drill`) | Physical SAT (P4) | Khôi phục toàn bộ DB + cấu hình + bản đồ từ NAS đạt `RPO <= 5 phút`, `RTO <= 15 phút`. |

---

## 5. Cơ Cấu Đội Ngũ Linh Hoạt & RACI Theo Từng Chặng

Dự án được thiết kế để có thể **khởi động tinh gọn trên PC công ty** (chưa cần tuyển ngay 10 người) rồi mở rộng dần khi bước sang giai đoạn thiết bị thật:

| Giai Đoạn | Quy Mô Đội Khuyến Nghị | Vai Trò & Phân Bổ Trách Nhiệm (RACI) |
| :--- | :---: | :--- |
| **Chặng 1: PC Virtual Lab (Phase 0 → Phase 2, 20 tuần)** | **2 – 4 Kỹ sư** *(hoặc 1–2 người full-stack mạnh nếu làm MVP dài hơn)* | - **1 System Architect / Algo + Go Lead (A/R):** Thiết kế lõi `traffic-engine`, `fleet-dispatch`, `order-orchestrator`, Contracts.<br/>- **1 Backend / OT Go Dev (R):** `map-topology`, `device-gateway` (DAL), `virtual-shuttle`, `virtual-plc`, `telemetry-replay`.<br/>- **1 Frontend Dev (R):** Web 2D Ops Console, Web Map Studio, Replay Studio (React + PixiJS).<br/>- *(Tùy chọn)* **1 QA / DevOps part-time (C/R):** Docker Compose, kịch bản chạy tải 24h & Virtual FAT. |
| **Chặng 2: Triển Khai Kho Thật (Phase 3 → Phase 4, 18 tuần)** | **5 – 7 Kỹ sư** | Giữ nguyên nhóm lõi trên và bổ sung:<br/>- **1–2 OT / PLC / Commissioning Engineer (R):** Khảo sát Wi-Fi kệ thép, đấu nối PLC thang nâng/băng tải/`SafeDoor`, chạy test thực địa.<br/>- **1 DevOps / QA Automation (R):** Dựng tủ Server + NAS + 4 VLAN + UPS, chạy Chaos Drill & 72h Burn-in SAT. |

### Cơ Cấu Phân Bổ Chi Phí Theo Giai Đoạn (Giảm Tối Đa Rủi Ro Đầu Tư)
- **Phase 0 – Phase 2 (Chặng PC Công Ty):** **~0% chi phí phần cứng** (chỉ chi phí nhân công phần mềm); kết thúc Phase 2 đã sở hữu **100% nền tảng phần mềm lõi + Digital Twin Simulator + WebGL 2D + Replay Studio** để demo thuyết phục.
- **Phase 3 – Phase 4 (Chặng Triển Khai Vật Lý):** Chỉ giải ngân chi phí mua sắm Server vật lý + NAS + UPS + Switch/Wi-Fi kệ thép + phần cứng Shuttle/PLC **sau khi đã vượt qua Cổng Duyệt Ngân Sách (P2.7)**.
