# 05. Bóc Tách Toàn Diện Megvii Hetu: Cái Gì Hay Để Giữ Lại & Cái Gì Cần Cải Tiến

Tài liệu này đóng vai trò **Bản Đánh Giá Kiến Trúc Phản Biện (Architectural Teardown & Trade-off Review)** đối với hệ thống Megvii Hetu (Hà Đồ) đã khảo sát trên máy ảo tham chiếu. Mục tiêu không phải sao chép máy móc hệ thống của nhà cung cấp, mà là **chắt lọc tri thức công nghiệp đã được kiểm chứng ngoài thực tế (Keep)** và **loại bỏ triệt để nợ kỹ thuật / điểm nghẽn kiến trúc (Redesign)** khi xây dựng một nền tảng RCS / WES độc lập quy mô lớn chạy trên hạ tầng máy chủ vật lý.

---

## 1. Bảng Ma Trận Tổng Hợp: Giữ Lại vs. Cải Tiến (12 Trụ Cột Kỹ Thuật)

| # | Trụ Cột Kỹ Thuật | Hiện Trạng Megvii Hetu | Quyết Định | Tóm Tắt Đề Xuất Cho Hệ Thống Riêng |
| :-: | :--- | :--- | :---: | :--- |
| **01** | **Mô hình 3 tầng `Task → Step → Command`** | Tách rõ đơn WMS (`task`), chặng theo thiết bị (`step` + `step_dependency`), lệnh nguyên tử (`command` + `package_id/seq`) và đồng bộ bàn giao (`t_station_flow`). | **GIỮ & NÂNG CẤP** | Giữ nguyên cấu trúc 3 tầng + Station Handover FSM; bổ sung **Saga/Compensating Transaction** khi hủy giữa chừng và phân tách khỏi DB điều hướng. |
| **02** | **Đồ thị bản đồ đa tầng & ràng buộc động học** | Hỗ trợ đa loại `sub_map` (`AGV`, `PS`, `SLAM`, `Elevator`, `PalletLine`), `map_link` liên tầng, thuộc tính vật lý chi tiết (`rail_type`, `no_rotate`, `pod_can_rotate`, `Bezier`, giới hạn tốc độ/kích thước/tải). | **GIỮ & CHUẨN HÓA** | Giữ toàn bộ ngữ nghĩa công nghiệp; **bỏ hoàn toàn lưu CSV** (`nodes`, `wait_zone_ids`), chuẩn hóa 3NF bằng bảng liên kết + xuất gói bản đồ chuẩn JSON/Protobuf có chữ ký SHA-256. |
| **03** | **Lõi Monolith `tes` (38 bảng, 20 crontab)** | Gom Map + Task + Global Dispatch + Pathfinding + Traffic Lock + Deadlock + Safe Area + Sim + Analytics vào 1 binary Go duy nhất. | **TÁCH TRIỆT ĐỂ** | Tách thành 6 microservices độc lập; đặc biệt cô lập **`traffic-routing-engine`** thành dịch vụ thời gian thực in-memory riêng biệt có SLA `< 20 ms`. |
| **04** | **Tầng phần cứng `hub-connecter` + Redis HA** | Tách riêng tầng kết nối robot & PLC (`S7`, `Modbus`, `SLMP`, `Elevator`), phân biệt `connect_type` (server/client), tự failover qua Redis heartbeat. | **GIỮ & MỞ RỘNG** | Giữ nguyên kiến trúc tách tầng & cơ chế Lease failover qua Redis; **nâng cấp** lên chuẩn **Device Abstraction Layer (DAL)** hỗ trợ gốc **VDA 5050 v2.x**, OPC-UA và bảng ánh xạ thanh ghi PLC động trong DB. |
| **05** | **Quản trị an toàn & chống kẹt (`SafeArea`, `Unloop`)** | Có `safe_area_info` dừng liên động AGV/Shuttle/Thang nâng theo cửa an toàn; có `t_navi_loop`/`t_navi_avoid` giải vòng lặp kẹt xe, `advance_avoid`, `can_be_deprived`. | **GIỮ & TỐI ƯU** | Giữ toàn bộ kịch bản an toàn công nghiệp (đây là "bí quyết sống còn" ngoài kho thật); nâng cấp bộ giải giao thông từ khóa MySQL sang **Time-Expanded Reservation (SIPP/CBS)** trong RAM + Redis Lua. |
| **06** | **Cơ chế `router` (OpenResty + `docker-gen`)** | Mount `/var/run/docker.sock` để tự sinh config Nginx reverse proxy HTTP/WS/gRPC, gắn `Trace-Id`, CORS, Prometheus metrics. | **THAY THẾ HIỆN ĐẠI** | Giữ tư duy **1 cổng vào thống nhất (HTTP/WS + gRPC)** và `Trace-Id` xuyên suốt, nhưng **bỏ mount `docker.sock`** (rủi ro bảo mật nghiêm trọng) — thay bằng **Envoy / Kong / Traefik** kết hợp Service Discovery chuẩn (Consul / etcd / K8s DNS). |
| **07** | **Tầng `plugin` tách nghiệp vụ khách hàng** | Tách kịch bản kho đặc thù ra JS plugin (`/data/share/jsplugin`) giao tiếp với lõi qua REST. | **GIỮ & CÔ LẬP** | Giữ triết lý "Core ổn định — Project tùy biến qua Plugin"; nâng cấp sang **WASM / QuickJS Sandbox** có giới hạn CPU/RAM/Timeout và giao tiếp qua Event Hook chuẩn thay vì gọi HTTP vòng vèo. |
| **08** | **Truyền thông EMQX (MQTT) + NSQ** | Dùng EMQX rất tốt cho thiết bị và đẩy 2D frame qua WS (`:28083`) kèm `MonitorFocus`. NSQ có cài nhưng lõi `tes` chưa tận dụng, lại dùng HTTP dày đặc & bảng `messages`. | **NÂNG CẤP EVENT-DRIVEN** | Giữ EMQX làm biên kết nối thiết bị & 2D WebSocket (bật TLS 1.3 + ACL nghiêm ngặt + VDA 5050); đưa **Message Queue (NSQ / NATS JetStream / Kafka)** vào làm xương sống giao tiếp bất đồng bộ giữa mọi microservice. |
| **09** | **Lưu trạng thái giao thông & ID trong MySQL** | Lưu `t_navi`, `t_navi_lock` trong MySQL; dùng `t_sequence` + stored function `f_incr()` sinh ID; lưu mốc giả `1971-01-01`. | **CẢI TIẾN TRIỆT ĐỂ** | Tách Hot State (`Redis` + RAM) khỏi Cold State (`PostgreSQL 16` phân vùng theo thời gian); thay `f_incr()` bằng **Snowflake / UUIDv7** sinh phân tán không khóa DB. |
| **10** | **Telemetry & Replay (`telegraf` tail file đĩa)** | `tes` và `hub-connecter` ghi file text ra `/data/share/*.txt`, `telegraf` tail định kỳ 5s đẩy vào InfluxDB (15 ngày) và Elasticsearch. | **THAY THẾ STREAMING** | Giữ nguyên tính năng **TESPlay (Replay lịch sử 2D)** và KPI phân tích hiệu suất (cực kỳ hữu ích khi debug & bán hàng); nhưng **bỏ cơ chế ghi/tail file đĩa** — stream thẳng từ MQ vào **TimescaleDB/ClickHouse + OpenSearch**. |
| **11** | **Triển khai máy vật lý (`Supervisord` + `docker run`)** | Quản lý container bằng `supervisord` gọi script `docker run --rm`, dùng `rank` + `pre-run-hook` chờ phụ thuộc, phụ thuộc license dongle `CodeMeter`/`hasplmd`. | **CHUẨN HÓA BARE-METAL HA** | Xây dựng kiến trúc triển khai **On-Premise Physical HA (2–3 node vật lý)** bằng **K3s/Kubernetes** hoặc **Docker Compose + Keepalived VIP + Patroni PG + Redis Sentinel**, bỏ hoàn toàn phụ thuộc dongle độc quyền, quản lý vòng đời bằng Declarative IaC (Ansible + Helm). |
| **12** | **Bảo mật & Chế độ Simulation** | Có sẵn chế độ `solo`/Simulation (`simulation_info`, `simulation_flow`) và `device_mode=1` mô phỏng; nhưng nhiều mật khẩu tĩnh trong YAML, không bật TLS nội bộ, ES tắt security. | **GIỮ SIM, SIẾT BẢO MẬT** | Đầu tư mạnh vào **Digital Twin Simulator** (chạy được 200+ xe ảo trước khi ra kho thật); đồng thời áp dụng **Zero-Trust OT/IT**, Vault/Secrets, mTLS, MQTT ACL và Audit Trail bất biến. |

---

## 2. Phân Tích Chuyên Sâu: Những "Mỏ Vàng Nghiệp Vụ" Bắt Buộc Phải Giữ Lại

Khi tự xây hệ thống điều phối robot từ đầu, 80% các đội kỹ sư thường chỉ làm được phần **"cho xe đi từ A đến B trên bản đồ phẳng"** và thất bại khi đưa vào kho vận hành 24/7. Hệ thống Hà Đồ bộc lộ rõ những bài toán thực tế đã phải trả giá nhiều năm ngoài hiện trường — đây là những thứ **cực kỳ giá trị cần giữ lại trong thiết kế của bạn**:

### 2.1. Tư Duy "Kho Đa Chủng Loại & Đa Tầng" Ngay Từ Kiến Trúc Ngày Đầu
- Không chỉ hỗ trợ 1 loại AGV mặt bằng: mô hình dữ liệu của Hà Đồ bao phủ đồng thời **S-AGV** (nâng kệ), **T-AGV** (nâng pallet), **PalletShuttle** (xe con thoi 4 hướng chạy trên hệ thống ray mẹ `MAIN_RAIL` & ray con `SUB_RAIL`), **Thang nâng (`Elevator`)**, **Băng tải (`PalletLine`)**, **Máy xếp/dỡ pallet (`FolderPallet`)**, **Cánh tay robot (`RobotArm`)** và **Thiết bị ngoại vi (Cửa cuốn/chống cháy, Cảm biến quang, Đèn Andon 3 màu)**.
- Cơ chế **`carry_mode`** phân biệt rõ 2 chiến lược liên tầng:
  1. `POD_TRANSFER`: Xe tầng 1 giao pallet cho thang nâng/băng tải, xe tầng 3 ra đón (tối ưu thông lượng khi mỗi tầng có xe trực).
  2. `VEHICLE_CROSS_FLOOR`: Bản thân xe 4-Way Shuttle đi vào cabin thang nâng để đổi tầng (tối ưu cân bằng tải xe giữa các tầng có mật độ xuất/nhập lệch nhau).

### 2.2. Các Cơ Chế Vận Hành Thực Chiến "Sống Còn" Ngoài Kho Thật
1. **Đa chế độ khóa & Cứu hộ (`who_lock`, `learn_mode`, `rescue_mode`, `homing_status`):**
   - Trong thực tế, kỹ sư bảo trì cần chiếm quyền 1 xe đang lỗi (`MANUAL_SUPER`) mà không làm hỏng bộ điều phối chung; cần chế độ **Học bản đồ/QR (`learn_mode`)**, **Xe cứu hộ (`rescue_mode`)** đi vào làn sâu kéo xe hỏng ra, và **Về tổ tự động (`homing`)** khi kho vắng đơn.
2. **Đặt chỗ trước & Cướp tác vụ (`book_node`, `can_be_deprived`, `advance_avoid`):**
   - Khi xe đang chạy rỗng đi đón pallet A, nếu phát sinh đơn khẩn cấp hoặc có pallet B gần hơn cùng làn, `can_be_deprived = true` cho phép bộ điều phối **hoán đổi (re-assign)** ngay lập tức trước khi xe hạ càng/nâng kệ — tăng thông lượng thực tế thêm **15–25%**.
   - `advance_avoid` chủ động đẩy xe rảnh ra khỏi hành lang hẹp trước khi xe đầy tải tới nơi, thay vì đợi 2 xe đối đầu mới xử lý.
3. **Liên động Vùng An Toàn (`safe_area_info` + `safe_stopping`):**
   - Khi công nhân mở cửa bảo vệ bước vào khu vực robot hoạt động, hệ thống không chỉ báo lỗi mà kích hoạt quy trình **Dừng an toàn đồng bộ** cả AGV, Shuttle lẫn Thang nâng trong vùng đó, đếm chính xác `stopped_devices` vs `pending_stop_devices`, và chỉ báo đèn xanh cho phép người vào khi toàn bộ thiết bị đã xác nhận dừng hẳn (`safe_stopping == STOPPED`).
4. **Cơ chế Giảm Tải Giám Sát 2D (`MonitorFocus` + `Snapshot/Delta`) & Trình Phát Lại (`TESPlay`):**
   - Đẩy toàn bộ tọa độ 200 xe ở 10 tầng về mọi trình duyệt sẽ làm nghẽn mạng và giật trình duyệt. Cách Hà Đồ cho UI đăng ký `setMonitorFocus(region, subMapIds)` + nhận `snapshot` rồi `delta` qua MQTT WebSocket là thiết kế chuẩn mực.
   - Tính năng ghi dữ liệu chuỗi thời gian để **phát lại (Replay)** là công cụ không thể thiếu để phân tích nguyên nhân kẹt xe lúc 2 giờ sáng và chứng minh trách nhiệm khi tích hợp với WMS/PLC bên thứ 3.
5. **Chẩn đoán mạng theo tọa độ (`network_check`) & Trích xuất log tự động (`device_log`):**
   - Lỗi phổ biến nhất trong kho AGV là **điểm mù Wi-Fi (roaming drop)**. Việc gắn `packet_loss` và `avg_rtt` vào từng `node_id` giúp vẽ bản đồ nhiệt chất lượng Wi-Fi trên mặt bằng kho để tối ưu vị trí lắp đặt Access Point.

---

## 3. Phân Tích Chuyên Sâu: Những Điểm Yếu Phải Cải Tiến Khi Xây Dự Án Lớn

### 3.1. Giải Phẫu Điểm Nghẽn Monolith `tes`
- **Vấn đề thực tế:** Trong `tes-conf.yaml`, một tiến trình Go đơn lẻ vừa chạy HTTP/gRPC API, vừa chạy **20 vòng `crontab`** (từ `hubDataReport` mỗi `0.5s`, `pushMonitorFocus` `1s`, `startGlobalDispatch` `2s`, đến `cleanHistoryData` `300s` và `analyseTask`), vừa làm Pathfinding, Deadlock Solver, vừa quản lý DB 38 bảng. Khi 1 truy vấn thống kê chậm (`tes_TesSqlSlowCounter`) hoặc GC pause tăng cao (như thấy trên dashboard Grafana `go_gc_duration_seconds`), toàn bộ vòng lặp giao thông thời gian thực bị giật theo!
- **Cải tiến bắt buộc:** Cô lập hoàn toàn **`traffic-routing-engine`** ra tiến trình riêng (ưu tiên **Rust** hoặc **Go tuned low-GC**), **tuyệt đối không chạy báo cáo/thống kê/SQL nặng** trên đường nóng điều phối giao thông.

### 3.2. Loại Bỏ Nút Thắt Cổ Chai Cơ Sở Dữ Liệu Trên Đường Nóng
- **Vấn đề thực tế:**
  - `t_sequence` + `f_incr()` dùng 1 dòng duy nhất trong MySQL làm bộ đếm toàn cục → tranh chấp khóa dòng khi throughput cao.
  - `t_navi` và `t_navi_lock` lưu trạng thái điều hướng/khóa vào bảng InnoDB.
  - `map_zone.nodes`, `segment.nodes`, `map_station.wait_zone_ids` dùng chuỗi CSV khiến việc kiểm tra "nút X thuộc những vùng/đoạn khóa nào" phải parse chuỗi toàn bộ.
- **Cải tiến bắt buộc:**
  - Dùng **Snowflake ID / UUIDv7** sinh tại ứng dụng (0 round-trip DB).
  - Khóa giao thông chạy hoàn toàn trên **In-Memory Reservation Table** của Leader `traffic-routing-engine` + đồng bộ **Redis Lua Script** để chịu lỗi failover; chỉ ghi checkpoint bất đồng bộ xuống PostgreSQL.
  - Chuẩn hóa toàn bộ bảng liên kết đồ thị (như đã thiết kế tại [03-database-schema-design.md](./03-database-schema-design.md)).

### 3.3. Giải Phóng Khỏi Khóa Chặt Phần Cứng (Vendor Lock-In) Bằng VDA 5050 + Canonical PLC
- **Vấn đề thực tế:** Trong `hub-connecter-init.sql`, ánh xạ 37 thanh ghi PLC (`12288..12384`) của thang nâng Megvii bị nhúng dạng JSON chuỗi cứng trong 1 dòng `hub_config`; `tes-http_api.yaml` lộ rõ 18 API riêng theo từng hãng PLC (`sendEleS7PLC`, `sendEleSlmpPLC`, `plcModbusControl`, `forwardLaminator`). Mỗi khi dự án đổi sang PLC hãng khác hoặc robot hãng thứ 3 (Hikrobot, Quicktron, MiR, tự chế ROS2), phải sửa code tận lõi `tes`!
- **Cải tiến bắt buộc:**
  - Định nghĩa **Canonical Command & Telemetry Schema** bất biến giữa lõi và `device-gateway`.
  - Hỗ trợ gốc chuẩn **VDA 5050 v2.x** cho mọi xe tự hành (giúp dự án của bạn dễ dàng tích hợp đồng thời cả xe tự đóng chạy ROS2/Nav2 lẫn xe thương mại của bất kỳ hãng nào).
  - Chuyển toàn bộ cấu hình thanh ghi PLC sang mô hình **Data-Driven Register Mapping (`plc_controllers` + `plc_register_mappings`)** có thể cấu hình trên giao diện web mà không cần biên dịch lại code.

### 3.4. Thay Thế Cơ Chế Ghi File Chia Sẻ (`telegraf`) & `docker.sock`
- **Vấn đề thực tế:**
  - `tes` ghi log ra file `/data/share/tes_log_*.txt`, rồi `telegraf` đọc file đẩy sang InfluxDB/ES. Khi chạy đa node vật lý (HA cluster), cơ chế shared local disk `/data/share` bị gãy hoặc đòi hỏi NFS phức tạp, đồng thời tốn IOPS đĩa rất lớn (thực tế log `tes/info.log` trên VM đã phình tới **387 MB** chỉ sau vài ngày!).
  - `router` mount trực tiếp `/var/run/docker.sock` (dù `:ro` nhưng vẫn làm lộ toàn bộ metadata/env chứa mật khẩu container và chỉ hoạt động trên 1 host đơn lẻ).
- **Cải tiến bắt buộc:**
  - Mọi service xuất log JSON có cấu trúc ra `stdout` (thu gom bằng Fluent Bit / Vector) và bắn telemetry trực tiếp qua **Message Queue** vào `telemetry-replay-service`.
  - Thay `router` bằng **Envoy / Traefik** dùng service discovery chuẩn (Consul / etcd / K3s) — chạy mượt cả trên 1 máy chủ vật lý lẫn cụm 3–5 máy chủ vật lý HA.

### 3.5. Tách Khỏi Mô Hình License Dongle & Nâng Chuẩn Bảo Mật Công Nghiệp
- **Vấn đề thực tế:** Thực tế khảo sát cho thấy chỉ cần dịch vụ `devops-auth-server` trả HTTP 500 trên `/api/v1/license` là toàn bộ `tes` bị crash loop liên tục; đồng thời các tệp YAML lưu mật khẩu rõ (`redis`, `mysql`, `influxdb`, `elastic`) và tắt bảo mật Elasticsearch (`xpack.security.enabled=false`).
- **Cải tiến bắt buộc:**
  - Tự chủ hoàn toàn phần mềm lõi (không phụ thuộc bên thứ 3). Nếu dự án của bạn sau này bán thương mại cho khách hàng cần cơ chế license, hãy thiết kế **Offline Signed License (Ed25519)** có **Grace Period (ân hạn 7–14 ngày)** và cảnh báo sớm — tuyệt đối **không bao giờ đánh sập đột ngột hệ thống đang điều khiển robot chạy trong kho**!
  - Tách biệt hoàn toàn **OT VLAN** (Robot, PLC, EMQX, Device Gateway) và **IT VLAN** (WMS, Web Console, Database, Observability), bật TLS/mTLS và mã hóa bí mật bằng Secret Manager.
