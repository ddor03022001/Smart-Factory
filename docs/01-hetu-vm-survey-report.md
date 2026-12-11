# 01. Báo Cáo Khảo Sát Thực Tế Hệ Thống Megvii Hetu (Hà Đồ)

> **Phạm vi & Nguyên tắc khảo sát:** Toàn bộ dữ liệu trong tài liệu này được thu thập trực tiếp từ máy ảo `NOTSPECIFIED` (`10.0.2.15`) thông qua MCP `hetu-vm-ssh` bằng các lệnh **chỉ đọc (`ls`, `find`, `cat`, `head`, `tail`, `grep`, `ps -ef`, `ss -tln`)**. Không chỉnh sửa tệp, không khởi động lại dịch vụ và không thay đổi cấu hình mạng/phần cứng để bảo toàn tuyệt đối license (CodeMeter / HASP).
>
> **Ghi chú quyền truy cập tài khoản SSH (`security`):** Khi chạy `docker ps` gặp lỗi quyền truy cập socket `/var/run/docker.sock`, `/etc/nginx/nginx.conf` có quyền `0600 root:root`, và `supervisorctl status` yêu cầu socket `/var/run/supervisor.sock` (`chmod=0700 root`). Toàn bộ danh sách container, port, mount volume và trạng thái tiến trình được đối chiếu đầy đủ từ `ps -ef`, `ss -tln`, `/etc/supervisor/conf.d/*.conf`, `/var/mgks/devops/instances/`, `/etc/mgks/devops/nginx/` và manifest triển khai `hetu.yaml`.

---

## 1. Thông Tin Gói Triển Khai & Cây Thư Mục Thực Tế

- **Đường dẫn gói triển khai:** `/data/mgks/somp/deploy/517966328112521216/unpack/`
- **Thông tin phiên bản (`info.json`):**
  ```json
  {
    "version": "旷宇荣希越南展厅-beta1-20261026-1",
    "description": "第一个版本",
    "pack_time": "2026-10-26 14:57:33"
  }
  ```

### 1.1. Cây Thư Mục `/data/mgks/somp/deploy/517966328112521216/unpack/srg/hetu/`

```text
/data/mgks/somp/deploy/517966328112521216/unpack/srg/hetu/
├── hetu.yaml                                   # Manifest triển khai 10 container biz.hetu (rank, ports, volumes, health_check)
├── sql/
│   ├── auth-init.sql                           # Khởi tạo DB `auth` (UTF8MB4) - bảng quản lý bởi Liquibase trong Java Auth
│   ├── hub-connecter-init.sql                  # Khởi tạo DB `hub_connecter` (3 bảng: device, device_callback, hub_config + seed PLC/proto)
│   ├── telegraf-init.iql                       # InfluxQL tạo DB `telegraf` với retention policy 15 ngày (rp_15_days)
│   ├── tes-clean.sql                           # Truy vấn kiểm tra dữ liệu > 90 ngày (task, step, command, t_navi_*, t_station_flow, task_dependency)
│   └── tes-init.sql                            # Schema lõi DB `tes` (101.6 KB, 38 bảng + stored function f_incr)
└── configs/
    ├── auth-application.yml                    # Cấu hình Spring Boot dịch vụ Auth (MySQL, JDBC Session, Liquibase, MegFace, RBAC)
    ├── auth-application.yml.tpl                # Template cấu hình Auth
    ├── file-broker-config.ini                  # Cấu hình dịch vụ lưu trữ tệp (OpenResty, giữ nguyên đuôi .tar.gz, .pb, .pcap)
    ├── hub-connecter-api.yaml                  # Domain gọi nội bộ hub-connecter & file-broker
    ├── hub-connecter-conf.yaml                 # Cấu hình lõi hub-connecter (Redis, MySQL/PG, MQTT, TCP 40002/8101, S7, Elevator, Upstream callbacks)
    ├── hub-connecter-http_api.yaml             # Khai báo endpoint HTTP của hub-connecter
    ├── pc-env.json                             # Cấu hình frontend PC (`appCode: 'unity'`, `company: 'domestic'`)
    ├── plugin-conf.yaml                        # Cấu hình JS Plugin Engine (port 8081, danh sách API gọi ngược sang TES)
    ├── router-access.json                      # Danh sách ACL JSON nạp bởi Lua trong router (`{}`)
    ├── router-default-http.conf                # Template OpenResty + docker-gen cho HTTP (:80, :8880) & gRPC (:50051)
    ├── router-default-https.conf               # Template OpenResty + docker-gen cho HTTPS (:443 TLS 1.2) + redirect nội bộ
    ├── router-router.crt                       # Chứng chỉ SSL cho router
    ├── router-router.key                       # Khóa riêng SSL cho router
    ├── telegraf-telegraf.conf                  # Cấu hình Telegraf tail /data/share/*.txt -> InfluxDB & Elasticsearch
    ├── tes-api.yaml                            # Domain liên kết của TES (auth, file-broker, hub-connecter, tes, web-eoms, plugin, wms)
    ├── tes-conf.yaml                           # Cấu hình lõi TES (Redis, MQTT routingRule, DB backend, 20 crontab, Influx, ES, Solo/Sim)
    ├── tes-http_api.yaml                       # Bảng định tuyến hành động HTTP từ TES sang hub-connecter (32 action), plugin (6), auth (5), wms, conveyor, web-eoms
    ├── tes-error_i18n_en-US.yaml               # Từ điển domain & mã lỗi đa ngôn ngữ (Tiếng Anh - 112 KB)
    ├── tes-error_i18n_{zh-CN,zh-TW,ja-JP,ko-KR,ru-RU,th-TH}.yaml  # 6 gói từ điển i18n khác
    ├── tes-tes_grafana.json                    # Dashboard Grafana giám sát runtime TES/Hub (Prometheus metrics)
    ├── tes-tes_grafana_statistics.json         # Dashboard thống kê vận hành TES
    ├── tes-tes_simulation_grafana.json         # Dashboard mô phỏng TES
    ├── web-eoms-env.json                       # Cấu hình frontend giám sát 2D EOMS (API, upload, MQTT WS :28083, Auth WS :16061)
    └── web-tesplay-env.json                    # Cấu hình frontend phát lại lịch sử TESPlay (API, upload :81, MQTT WS :28083)
```

### 1.2. Cây Thư Mục `/etc/nginx/` và Các Tầng Nginx Thực Tế

Trên máy ảo có **3 tầng Nginx/OpenResty độc lập**:

```text
1. Host Nginx (/etc/nginx/ - PID 1172, /usr/sbin/nginx -c /etc/nginx/nginx.conf)
/etc/nginx/
├── nginx.conf              # Quyền 0600 root:root (không đọc được từ user security)
├── conf.d/                 # Trống
├── modules -> /usr/lib/nginx/modules
├── mime.types
├── fastcgi_params
├── scgi_params
└── uwsgi_params

2. DevOps Infra Nginx (Container `devops-nginx` - /etc/mgks/devops/nginx/)
/etc/mgks/devops/nginx/
├── http.conf.d/
│   ├── devops.conf                 # Reverse proxy :5080 -> devops-manager (:5432)
│   ├── devops-auth-server.conf     # Reverse proxy :5481 -> devops-auth-server (:5480, kiểm tra license /api/v1/license)
│   └── devops-nginx-status.conf    # Endpoint trạng thái cho nginx-vts-exporter (:5083)
└── stream.conf.d/                  # Trống

3. Hetu Business API Gateway (Container `mgks.biz.hetu.router` - OpenResty + docker-gen)
   -> Lắng nghe trực tiếp :80, :443, :8880 (HTTP/WS) và :50051 (gRPC HTTP/2)
   -> Dùng template router-default-http.conf / router-default-https.conf trong thư mục hetu/configs/
```

---

## 2. Danh Sách Dịch Vụ & Kiến Trúc Runtime (Supervisor + Docker)

Toàn bộ các dịch vụ trên máy ảo được **Supervisord** (`PID 1065`, `/etc/supervisor/supervisord.conf`, nạp `/etc/supervisor/conf.d/*.conf`) quản lý dưới dạng tiến trình host hoặc `docker run --rm` thông qua `/var/mgks/devops/instances/<instance>/run.sh`.

### 2.1. Nhóm Dịch Vụ Nghiệp Vụ Hà Đồ (`biz.hetu` - 10 Container)

Thứ tự khởi động được điều khiển bằng trường `rank` trong `hetu.yaml` (dịch vụ rank cao chạy `devops-svcctl pre-run-hook` chờ healthcheck các dịch vụ rank thấp hơn):

| Instance Name | Rank | Công Nghệ / Runtime | Cổng Host → Container | Vai Trò & Trách Nhiệm Thực Tế |
| :--- | :---: | :--- | :--- | :--- |
| `mgks.biz.hetu.router` | 1 | OpenResty (Nginx + Lua) + `docker-gen` | `80:80`, `443:443`, `8880:8880`, `50051:50051` | **API Gateway & Service Discovery Proxy** (KHÔNG phải tìm đường). Mount `/var/run/docker.sock:ro`, tự sinh route `/<SERVICE_NAME>/` và gRPC `/<SERVICE_NAME>.`, xử lý CORS, Trace-ID, Lua ACL, WebSocket upgrade, Prometheus metrics. |
| `mgks.biz.hetu.plugin` | 1 | Go + JS Plugin Engine | `10829:8081` | **Dịch vụ mở rộng nghiệp vụ & kịch bản tùy biến**. Mount `/data/share/jsplugin/tes/case` và `.../hub-connecter/case`. Nhận trigger từ TES (`/apiv1/initStartEnv`, `incrInTask`, `incrOutTask`, ...) và gọi ngược API `/apiv2/*` của TES để tạo task, chiếm/nhả station, thao tác pod. |
| `mgks.biz.hetu.file-broker` | 5 | OpenResty File Server | `81:80` | **Dịch vụ quản lý tệp tĩnh & bản đồ**. Lưu trữ file bản đồ `.map`, `.pb` (Protobuf), bản đồ lưới SLAM, file log thiết bị `.tar.gz`, gói bắt gói tin `.pcap` tại `/data/lbg/file-broker/data`. |
| `mgks.biz.hetu.telegraf` | 6 | Telegraf | *(internal)* | **Pipeline thu thập Telemetry & Log**. Tail các tệp line-protocol tại `/data/share/{action_log,tes_log_*,hub_log_*}.txt`, định tuyến `robot_status_duration*` & `trace_play*` vào **InfluxDB** và `tes_log*` vào **Elasticsearch**. |
| `mgks.biz.hetu.web-eoms` | 8 | Nginx Static SPA | `16054:80` | **Web UI Giám sát & Điều hành (EOMS)**. Gọi API qua `router` (`http://devops-manager`), nhận luồng 2D thời gian thực qua MQTT WebSocket (`ws://devops-manager:28083`) và thông báo qua Auth WS (`ws://devops-manager:16061/forward/message`). |
| `mgks.biz.hetu.auth` | 10 | Java (Spring Boot + Liquibase + MyBatis) | `16061:8080` | **Xác thực, Phân quyền RBAC, Quản lý phiên & Thông báo**. Lưu session trên MySQL DB `auth` (`spring.session.store-type: jdbc`), quản lý tài nguyên menu/nút bấm, audit log, hỗ trợ đăng nhập PC/PDA và MegFace. |
| `mgks.biz.hetu.pc` | 10 | Nginx Static SPA | `16076:80` | **Cổng giao diện Unified Portal PC** (`appCode: unity`), điểm vào mặc định khi truy cập `/` trên trình duyệt desktop (`/pc/login`). |
| `mgks.biz.hetu.web-tesplay` | 10 | Nginx Static SPA | `16207:80` | **Web UI Phát lại & Mô phỏng (TESPlay)**. Trực quan hóa dữ liệu lịch sử từ InfluxDB/TES qua MQTT WebSocket (`ws://devops-manager:28083`) để phân tích tắc nghẽn và tối ưu kịch bản mô phỏng. |
| `mgks.biz.hetu.hub-connecter` | 40 | Go | `10163:10163`, `8101:8101`, `19999:19999`, `32000-32010`, `40002:40002` | **Device & PLC Protocol Gateway (Tầng trừu tượng hóa phần cứng)**. Quản lý kết nối socket TCP/TLS với AGV/AMR/Shuttle (`:40002`/`:40802`), giao tiếp PLC (`Siemens S7`, `Modbus TCP`, `Mitsubishi SLMP`), thang nâng, băng tải, RFID, cánh tay robot; đồng bộ trạng thái qua Redis, MQTT và HTTP Callback lên TES. |
| `mgks.biz.hetu.tes` | 50 | Go (Gin + gRPC + GORM) | `10128:8080`, `10134:50051` | **Lõi Điều Phối Trung Tâm (Task Execution System - Hetu Core)**. Gánh toàn bộ: quản lý bản đồ đa tầng, phân rã Task → Step → Command, gán xe toàn cục (Global Dispatch), **Tìm đường (Pathfinding)**, **Điều khiển giao thông & Khóa đoạn/vùng**, **Phát hiện & giải vòng lặp kẹt xe (Deadlock/Unloop)**, vùng an toàn (Safe Area), sạc tự động, mô phỏng, phân tích hiệu suất và phát khung hình 2D qua MQTT. |

> **Quan sát trạng thái runtime tại thời điểm khảo sát:** Tất cả các container hạ tầng (`mysql`, `redis`, `emqx`, `nsq*`, `elasticsearch`, `influxdb`, exporters) và các container `router`, `plugin`, `file-broker`, `telegraf`, `web-eoms`, `web-tesplay`, `pc`, `hub-connecter`, `auth` đều đang chạy và mở cổng trên `ss -tln`. Riêng `mgks.biz.hetu.tes` trong log `/var/log/megvii/devops/instances/megvii.biz.hetu.tes/info.log` đang kiểm tra license qua `GET http://10.0.2.15:5481/api/v1/license` (nhận HTTP 500 từ `devops-auth-server`) và thực hiện `pre-run-hook` chờ `auth`. Chúng tôi giữ nguyên hiện trạng 100%, không can thiệp.

### 2.2. Nhóm Hạ Tầng Middleware & Giám Sát (`infra.*` & `devops-*`)

| Dịch Vụ / Container | Phiên Bản | Cổng Mở (`ss -tln`) | Vai Trò Trong Hệ Sinh Thái |
| :--- | :--- | :--- | :--- |
| `mgks.devops-hotstandby-infra.storage.mysql` | MySQL 8.0 (host net) | `3306`, `33060` | Cơ sở dữ liệu quan hệ chính cho 3 DB: `tes`, `hub_connecter`, `auth`. |
| `mgks.infra.storage.redis` | Redis 7.2.4 (host net) | `6379` | Trạng thái nóng thời gian thực, khóa phân tán, đăng ký heartbeat `hub-connecter`, cache thiết bị/thang nâng (`armredis`). |
| `mgks.infra.storage.emqx` | EMQX 5.1.1 | `1883` (MQTT), `28083→8083` (WS), `1884→8081` (API), `18083` (UI) | Broker Pub/Sub thời gian thực cho telemetry/điều khiển thiết bị & đẩy snapshot 2D ra trình duyệt. |
| `mgks.infra.storage.nsqd` / `nsqlookupd` / `nsqadmin` | NSQ v1.2.1 | `4150/4151`, `4160/4161`, `4171` | Hàng đợi thông điệp bất đồng bộ tầng hạ tầng dùng chung (phục vụ tích hợp WES/WCS/WMS khi triển khai đa phân hệ). |
| `mgks.infra.storage.influxdb` | InfluxDB 1.8.10 | `8086`, `8083` | Cơ sở dữ liệu chuỗi thời gian lưu `trace_play*` và `robot_status_duration*` (lưu 15 ngày). |
| `mgks.infra.storage.elasticsearch` | Elasticsearch 7.16.2 | `9200`, `9300` | Lưu trữ và tìm kiếm log trực quan `tes_log*` (index `tes`). |
| DevOps Control Plane | Prometheus / Grafana / Alertmanager / CoreDNS / etcd / Registry / Auth / SOMP / CodeMeter | `5432`, `5434`, `5435`, `5439`, `5480/5481`, `5080`, `5000`, `53`, `1947` | Điều phối triển khai cluster, DNS nội bộ (`devops.local`, `hetu.biz.devops.local`), giám sát metrics/cảnh báo (DingTalk `:8060`) và xác thực license phần cứng/mềm (`hasplmd`, `CodeMeterLin`). |

---

## 3. Phân Tích Chi Tiết Database Schema Hiện Tại

### 3.1. Cơ Sở Dữ Liệu `tes` (`tes-init.sql` — 38 Bảng + 1 Stored Function)

Schema `tes` thể hiện kiến trúc dữ liệu cực kỳ giàu nghiệp vụ công nghiệp kho thông minh, chia thành 7 cụm chức năng:

| Cụm Chức Năng | Danh Sách Bảng Thực Tế | Đặc Điểm Cốt Lõi Ghi Nhận |
| :--- | :--- | :--- |
| **1. Bản đồ & Topo đa tầng (11 bảng)** | `map_region_info`, `map_history`, `map_draft`, `map_sub_map`, `map_node`, `map_edge`, `map_link`, `map_station`, `map_zone`, `map_qr_info`, `map_node_alias`, `map_landmark`, `map_work_point`, `map_canvas`, `map_canvas_label` *(15 bảng)* | Hỗ trợ nhiều loại sub-map (`10`: AGV, `11`: PS 4-way shuttle, `12`: Speedy shuttle, `13`: Box line, `15`: Pallet conveyor, `16`: SLAM, `26`: Elevator). Node có đầy đủ ràng buộc vận hành (`no_rotate`, `pod_can_rotate`, `no_avoid`, `no_stop`, `rail_type` ray mẹ/con, `high_precision`, `charge_point`). Edge hỗ trợ đường thẳng & Bezier (`control_points`), giới hạn tốc độ/gia tốc/kích thước/tải trọng, điều hướng tương đối & tránh vật cản. `map_link` nối liên tầng/liên sub-map. |
| **2. Đội xe & Phân nhóm (3 bảng)** | `robot`, `robot_group`, `robot_group_zone_relation` | Quản lý đa lớp thiết bị: `PalletShuttle` (PS), `T-AGV`, `S-AGV`, `Elevator`, `PalletLine`, `Door`, `SafeDoor`, `FolderPallet`, `Photoelectric`, `ThreeColorLight`, `Laminator`, `Check`. Có khóa nhiều tầng (`lock_status`, `manual_lock`, `pre_lock_status`, `who_lock`: SUPER/TES/WCS), trạng thái đặt trước (`book_node`, `book_expire_time`), chế độ học/cứu hộ/debug (`learn_mode`, `rescue_mode`, `debug_mode`), trạng thái dừng an toàn (`safe_stopping`) và về tổ (`homing_status`). |
| **3. Container / Pallet (4 bảng)** | `frame`, `frame_cold`, `pod_layout`, `pod_log` | Quản lý container theo 3 kiểu vị trí (`position_type`: `0` tại điểm, `1` trên robot, `2` gắn container khác), có hỗ trợ xếp chồng/ngăn (`basket_index`, `current_z`), hướng (`current_dir`), kích thước & kiểu càng nâng (`fork_type`: có mã / không mã), tách bảng lạnh `frame_cold` và log vòng đời `pod_log`. |
| **4. Nhiệm vụ & Thực thi (6 bảng)** | `task`, `task_dependency`, `step`, `step_dependency`, `command`, `t_station_flow` | Phân cấp 3 tầng chặt chẽ: **Task** (nghiệp vụ từ WMS/WES: di chuyển, vận chuyển pod, sạc, đổi tầng, khóa vùng) → **Step** (chặng theo từng thiết bị: xe chạy, gọi thang, thang nâng, thiết bị ngoài; hỗ trợ `can_be_deprived` cướp/nhường xe, `dep_step_id` phụ thuộc bước) → **Command** (lệnh cấp thấp có `package_id`/`seq`, `cmd_status`, `send_status`, `plc_code`/`db_number`, `is_unloop`). `t_station_flow` đồng bộ bàn giao giữa 2 trạm gửi/nhận (ví dụ AGV ↔ Thang nâng ↔ Pallet Shuttle). |
| **5. Giao thông & An toàn (6 bảng)** | `t_navi`, `t_navi_loop`, `t_navi_avoid`, `t_navi_lock`, `segment`, `safe_area_info` | `t_navi` lưu đoạn đã đặt trước (`reserve`), lộ trình kế hoạch (`plan`), đoạn trùng (`common_path`), lộ trình né (`avoid_plan`), trạng thái tắc (`block`). `t_navi_loop` & `t_navi_avoid` theo dõi vòng lặp kẹt xe (deadlock) và kế hoạch giải phóng. `segment` định nghĩa **đoạn/vùng kiểm soát giao thông** (`nodes`, `reserve_time`). `safe_area_info` quản lý khóa liên động cửa an toàn (Safe Door) dừng toàn bộ AGV/Shuttle/Thang nâng trong vùng. |
| **6. PLC, Sự cố & Outbox (6 bảng)** | `plc_info`, `abnormal`, `device_error`, `messages`, `rate_limit`, `config`, `t_sequence` (+ hàm `f_incr`) | `plc_info` quản lý kết nối PLC (S7-1200/1500/SMART, HTTP đọc/ghi). `messages` thực thi mẫu Outbox gửi & thử lại callback cho hệ thống ngoài. `rate_limit` giới hạn lưu lượng API động. `t_sequence` + `f_incr()` sinh ID tăng dần tập trung (bước nhảy 2000). |
| **7. Mô phỏng, Vận hành & Phân tích (10 bảng)** | `warehouse`, `simulation_info`, `simulation_flow`, `impl_job`, `template`, `clean_qr`, `statistics`, `analyse_task`, `analyse_task_2`, `analyse_step_2`, `analyse_robot`, `device_log`, `network_check`, `opt_log` | Hỗ trợ chạy mô phỏng tiền dự án (phân tích lưu lượng, tỷ lệ cản trở pallet), vệ sinh mã QR (`clean_qr`), đo độ trễ/mất gói Wi-Fi theo từng node (`network_check`), trích xuất log tự động khi lỗi (`device_log`), và tính toán KPI chi tiết (thời gian chạy rỗng/đầy tải, thời gian chờ thang/bàn giao, số lần xoay). |

### 3.2. Cơ Sở Dữ Liệu `hub_connecter` (`hub-connecter-init.sql` — 3 Bảng)

1. **`device`**: Lưu danh sách thiết bị phần cứng gắn với từng instance `hub-connecter` (`sn`, `device_type`, `ip`, `params` tới 5120 ký tự, `connecter_ip`, `connecter_host`, `connect_type`: `0` hub làm server / `1` hub làm client, `device_mode`: `0` thật / `1` giả lập). Unique key `(sn, device_type)`.
2. **`device_callback`**: Ánh xạ `device_type` → `url` callback thông báo lên hệ thống cấp trên.
3. **`hub_config`**: Cấu hình động theo `class`/`key`:
   - `conf/conf`: Ánh xạ mã `device_type` sang `protoType` (giao thức `1`, `2`, `3`, `5`, `14`, `15`, `106`, `142`), chu kỳ heartbeat (`1s`, expire `2s`), chu kỳ retry kết nối (`3s`).
   - `devices/megviiElevator`: Bảng địa chỉ thanh ghi PLC (Modbus/Holding Register từ `12288` đến `12384`) cho thang nâng Megvii (LifeCounter, SRMNum, WorkID, WorkType, Start/End Position & Layer, CurrentLayer, Coordinate, Velocity, HaveCargo, HaveCar, GuardStatus, AlarmInfo1-4, InteractiveStatus).
   - `devices/standard`: Cấu hình TLS cho giao thức robot tiêu chuẩn.
   - `devices/jsplugin`: Cấu hình plugin JS tùy biến giao thức tại tầng gateway.

### 3.3. Cơ Sở Dữ Liệu `auth` (`auth-init.sql` + `auth-application.yml`)

- `auth-init.sql` chỉ tạo database `auth`; toàn bộ bảng người dùng, vai trò, tài nguyên menu, phiên đăng nhập (`SPRING_SESSION`) và lịch sử đăng nhập được quản lý tự động bằng **Liquibase** (`classpath:liquibase/master.xml`) khi container Java `auth` khởi chạy.

---

## 4. Ma Trận Giao Tiếp Thực Tế Giữa Các Thành Phần

Dựa trên đối chiếu chéo `tes-conf.yaml`, `tes-api.yaml`, `tes-http_api.yaml`, `hub-connecter-conf.yaml`, `plugin-conf.yaml`, `router-default-http.conf`, `web-eoms-env.json`, `web-tesplay-env.json`, `telegraf-telegraf.conf` và log chạy thực tế:

| Luồng Giao Tiếp | Giao Thức / Middleware | Chi Tiết Thực Tế Từ Cấu Hình & Log |
| :--- | :--- | :--- |
| **Client (EOMS / TESPlay / WMS) → Services** | HTTP/HTTPS/WS (`:80`, `:443`, `:8880`) & gRPC (`:50051`) qua **`router`** | Mọi lời gọi `/tes/*`, `/hub-connecter/*`, `/auth/*`, `/plugin/*`, `/file-broker/*`, `/web-eoms/*` đi qua `router` (OpenResty + `docker-gen`), tự gắn `X-RequestId`/`Trace-Id`. |
| **TES → Hub-Connecter (Điều khiển & Quản lý)** | HTTP REST (`http://devops-manager/hub-connecter/...`) | 32 action trong `tes-http_api.yaml`: quản lý vòng đời thiết bị (`/device/add|remove|update`, `/device/networkCheck`), phát lệnh robot (`/publish/control|manage|data|manageMapData`), điều khiển & đọc ghi PLC (`/device/readS7PLC`, `/device/writeS7PLC`, `/device/plcModbusControl`, `/device/readPlcSlmpReports`, `/device/sendEleS7PLC`, `/device/sendEleSlmpPLC`, `/device/forwardDeviceSignals`). |
| **Hub-Connecter → TES (Phản hồi & Dữ liệu thiết bị)** | HTTP Callback + MQTT (`devops-manager:1883`) | Cấu hình `upstream` trong `hub-connecter-conf.yaml` chia 2 mức ưu tiên: **L0** (`TOPIC_MANAGE` → `/tes/apiv2/robot/manageResponseNotify`, `TOPIC_CONTROL` → `/tes/apiv2/robot/controlResponseNotify`) và **L1** (`TOPIC_DATA` → `/tes/apiv2/robot/dataResponseNotify`). Đồng thời trao đổi sự kiện qua EMQX. |
| **TES ↔ Thiết bị & Giao diện 2D qua EMQX** | MQTT TCP (`:1883`) & MQTT WebSocket (`:28083`) | `routingRule` trong `tes-conf.yaml` phân tách 2 nhóm topic với QoS khác nhau: **Device plane** (`megvii/device/report/*` QoS 0, `megvii/device/control_response/*` QoS 1, `megvii/device/control/*` QoS 2, `megvii/plc/device/*` QoS 1) và **Monitor plane** (`megvii/monitor/tracePlay/*` QoS 1, `megvii/monitor/alive/*` QoS 1, `megvii/monitor/*` QoS 0, `/monitor/frame`, `/monitor/abnormal`). Trình duyệt EOMS gọi `POST /apiv2/triggerPush` & `/apiv2/setMonitorFocus` rồi nhận khung hình qua WS MQTT. |
| **TES ↔ Plugin (Tùy biến nghiệp vụ)** | HTTP REST hai chiều | TES gọi Plugin: `/apiv1/initStartEnv`, `initRegionInventory`, `incrInTask`, `incrOutTask`, `stopTask`, `getTaskProcess`. Plugin gọi TES: `/apiv2/newMovePodTask`, `occupyStation`, `releaseStation`, `setStationInteractiveStatus`, `multiAddPod`, `setMessageCallback`, `getStorageLaneList`, `getRegionList`. |
| **Hub-Connecter ↔ Redis (HA & Failover)** | Redis (`devops-manager:6379`) | Mỗi 1 giây `crontab.Heartbeat` cập nhật `connecter-online` và `connecter-heartbeat:<host>` (TTL 2s); mỗi 5 giây `crontab.ReconnectDevice` kiểm tra `device WHERE connecter_host NOT IN (alive_hosts) AND connect_type = 1` để tự động tiếp quản kết nối PLC/Robot khi node hub gặp sự cố. |
| **TES / Hub-Connecter → InfluxDB & Elasticsearch** | Shared Volume `/data/share` → `telegraf` | `tes` & `hub-connecter` ghi file `action_log.txt`, `tes_log_*.txt`, `hub_log_*.txt` theo định dạng Influx Line Protocol; `telegraf` đọc định kỳ 5s đẩy metric trạng thái/replay vào InfluxDB và log sự kiện vào Elasticsearch. |
| **Hạ tầng NSQ (`nsqd`/`nsqlookupd`)** | TCP `:4150` / HTTP `:4151`, `:4160/4161` | Được triển khai sẵn ở tầng `infra.storage` của nền tảng MGKS DevOps để phục vụ hàng đợi sự kiện bất đồng bộ khi tích hợp đầy đủ bộ `wes` / `cst-wcs` / `cst_wms_new`. Trong cụm Hetu độc lập hiện tại, `tes` đang dùng bảng Outbox `messages` + crontab `retryMessage` (10s) để bảo đảm chuyển phát callback HTTP. |

---

## 5. Đánh Giá Điểm Mạnh & Hạn Chế Làm Cơ Sở Thiết Kế Dự Án Mới

### Điểm mạnh cần kế thừa
1. **Mô hình hóa bài toán kho đa tầng & đa chủng loại cực kỳ thực chiến:** Hỗ trợ đồng thời AGV nâng kệ (`S-AGV`), AGV nâng pallet (`T-AGV`), xe con thoi 4 hướng (`PalletShuttle`), thang nâng (`Elevator`), băng tải (`PalletLine`) và liên động an toàn (`SafeDoor`, `ThreeColorLight`).
2. **Cơ chế phân rã Task → Step → Command + Station Flow:** Tách bạch mục tiêu nghiệp vụ (WMS) với lịch trình đa chặng/đa thiết bị (liên tầng) và lệnh phần cứng nguyên tử.
3. **Khả năng chống kẹt (Deadlock/Loop) & Cứu hộ thực tế:** Đã tính đến né xe sớm (`advance_avoid`), giải vòng lặp (`t_navi_loop`/`t_navi_avoid`), cướp/nhường tác vụ (`can_be_deprived`), chế độ học/cứu hộ và khóa vùng an toàn.
4. **Cơ chế phân tách tầng giao thức (`hub-connecter`) có HA failover qua Redis.**

### Hạn chế cần khắc phục trong dự án mới
1. **Điểm nghẽn đơn khối (Monolith) tại `tes`:** Gộp chung 8 miền trách nhiệm và 20 tác vụ nền (`crontab`) vào một tiến trình Go duy nhất dùng chung 38 bảng MySQL, gây khó khăn khi mở rộng ngang (scale độc lập tầng tìm đường/giao thông với tầng nghiệp vụ) và tăng bán kính ảnh hưởng khi sự cố.
2. **Dữ liệu phi chuẩn hóa (Denormalized CSV & JSON blobs):** Các cột `nodes`, `wait_zone_ids`, `station_codes`, `sub_map_ids` lưu chuỗi phân cách dấu phẩy khiến truy vấn ràng buộc, toàn vẹn tham chiếu và lập chỉ mục kém hiệu quả.
3. **Khóa giao thông ghi xuống DB quan hệ (`t_navi`, `t_navi_lock`):** Khi quy mô đội xe tăng lên hàng trăm xe ở tần suất cập nhật 5–10 Hz, việc đồng bộ trạng thái điều hướng qua MySQL dễ gây tranh chấp lock và tăng độ trễ p99; cần tách **Hot Real-Time State (In-Memory + Redis)** khỏi **Cold Audit/Persistence (SQL)**.
4. **Pipeline log/telemetry qua file chia sẻ (`telegraf` tail file) & chưa khai thác triệt để Message Queue (NSQ/NATS/Kafka):** Cần chuyển sang kiến trúc Event-Driven dùng Message Queue cho luồng sự kiện nghiệp vụ, lệnh thiết bị và telemetry streaming.
5. **Chuẩn hóa giao thức robot mở:** Bổ sung hỗ trợ gốc chuẩn công nghiệp **VDA 5050 v2.x** ngay trong tầng Device Abstraction Layer để tránh phụ thuộc cứng vào phần cứng một hãng duy nhất.
